import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type {} from '@deepseek-ai/dsh-tools'
import { History } from './history.js'
import {
  parseTestFailure,
  readWorkspaceChanges,
  recordTestFailure,
  recordWorkspaceChanges,
  type DynamicScope,
} from './parser.js'
import {
  acknowledge,
  invoke,
  relevant,
  request,
  validate,
  version,
  type Config,
} from './bridge.js'

export const name = 'devcontext'
export const inject = ['tools']
interface State {
  epoch: number
  pending: boolean
  revision: string
  active?: AbortController
  history: History
  recheckAt: number
  dynamic?: DynamicScope
  lastWorkspaceKey?: string
  collectMs?: number
}

export function apply(ctx: Context, c: Config) {
  register(ctx, c, invoke)
}

export function register(ctx: Context, c: Config, run: typeof invoke) {
  if (!c || c.mode === 'off') return
  validate(c)
  const states = new WeakMap<Agent, State>()
  const stopping = new AbortController()
  ctx.effect(() => () => stopping.abort())
  ctx.on('agent/assistant-stream', ({ agent }) => {
    try {
      for (const id of states.get(agent)?.history.exposed() ?? [])
        acknowledge(c, id, 'exposed', stopping.signal)
    } catch {
      /* Missing visibility cannot establish exposure. */
    }
  })
  ctx.on('tools/result', (exec, result) => {
    const a = exec.agent
    if (
      !a ||
      exec.host ||
      exec.signal.aborted ||
      !/^(bash|pwsh|shell|test)$/i.test(exec.name)
    )
      return
    try {
      const begin = performance.now()
      const state = states.get(a)
      if (!result.isError) {
        if (c.triggerOnChange) {
          const obs = readWorkspaceChanges(c)
          if (obs && obs.status === 'ok') {
            const wsKey = JSON.stringify(obs.paths)
            const prevKey = state?.lastWorkspaceKey ?? JSON.stringify([])
            if (wsKey !== prevKey) {
              const recorded = recordWorkspaceChanges(c, obs)
              if (recorded) {
                const revision = version(c)
                state?.active?.abort()
                states.set(a, {
                  epoch: (state?.epoch ?? 0) + 1,
                  pending: true,
                  revision,
                  history: state?.history ?? new History(a.session),
                  recheckAt: 0,
                  dynamic: recorded.scope,
                  lastWorkspaceKey: wsKey,
                  collectMs: performance.now() - begin,
                })
                return
              }
            } else {
              // Unchanged workspace state: keep existing history intact, never re-inject!
              return
            }
          } else if (obs && obs.status === 'error') {
            // Collection error must never invalidate or alter existing suggestions.
            return
          }
          const revision = version(c)
          if (state && state.revision !== revision) {
            state.active?.abort()
            states.set(a, {
              epoch: state.epoch + 1,
              pending: true,
              revision,
              history: state.history,
              recheckAt: 0,
              dynamic: state.dynamic,
              lastWorkspaceKey: state.lastWorkspaceKey,
              collectMs: 0,
            })
            return
          }
          if (state) return
        }
        if (state) {
          state.active?.abort()
          if (!state.history.size) states.delete(a)
        }
        return
      }
      const combined = [
        result.error.message,
        ...result.content.filter((b) => b.type === 'text').map((b) => b.text),
      ].join('\n')
      let dynamic = state?.dynamic
      let collectMs = 0
      let lastWorkspaceKey = state?.lastWorkspaceKey
      if (c.dynamicTestRun) {
        const parsed = parseTestFailure(combined, c.root)
        if (!parsed && !relevant(c, combined)) return
        if (parsed) {
          const obs = c.triggerOnChange ? readWorkspaceChanges(c) : undefined
          const recorded = recordTestFailure(c, parsed, obs)
          if (recorded) {
            dynamic = recorded.scope
            collectMs = performance.now() - begin
          } else return
          if (obs?.status === 'ok') lastWorkspaceKey = JSON.stringify(obs.paths)
        }
      } else if (
        !relevant(c, result.error.message) &&
        !result.content.some((b) => b.type === 'text' && relevant(c, b.text))
      ) {
        return
      }
      const revision = version(c)
      if (state?.revision === revision) return
      state?.active?.abort()
      states.set(a, {
        epoch: (state?.epoch ?? 0) + 1,
        pending: true,
        revision,
        history: state?.history ?? new History(a.session),
        recheckAt: 0,
        dynamic,
        lastWorkspaceKey,
        collectMs,
      })
    } catch {
      states.get(a)?.active?.abort()
    }
  })
  ctx.on('agent/pre-step', async ({ agent, signal }, next) => {
    const decision = await next()
    if (decision.kind !== 'enter') return decision
    // Validate any injections deferred from a previous pre-step.
    const state = states.get(agent)
    const messages = decision.messages.filter((m) => {
      if (m.source.kind !== 'devcontext') return true
      if (!state || m.source.form !== 'recall') return false
      try {
        return state.history.admit(
          m.source.decision,
          m.id,
          m.source.validUntil > Date.now() &&
            m.source.version === version(c) &&
            !signal.aborted &&
            !stopping.signal.aborted,
        )
      } catch {
        return false
      }
    })
    try {
      if (
        state &&
        !state.active &&
        !signal.aborted &&
        !stopping.signal.aborted
      ) {
        const revision = version(c)
        if (
          state.pending ||
          revision !== state.revision ||
          (state.history.size && Date.now() >= state.recheckAt)
        ) {
          if (revision !== state.revision) state.epoch++
          state.revision = revision
          state.pending = false
          const started = Date.now()
          state.active = new AbortController()
          const cancel = AbortSignal.any([
            signal,
            state.active.signal,
            stopping.signal,
          ])
          try {
            const history = state.history.check()
            const collectMs = state.collectMs ?? 0
            state.collectMs = 0
            history.collectMs = collectMs
            const baseLimit = Math.min(c.timeoutMs ?? 280, 300)
            const remainingLimit = Math.floor(baseLimit - collectMs)
            if (remainingLimit < 1) return { ...decision, messages }
            const effectiveConfig =
              collectMs > 0 ? { ...c, timeoutMs: remainingLimit } : c
            const items = await run(
              effectiveConfig,
              request(c, 'dsh', agent.id, state.epoch, state.dynamic),
              cancel,
              undefined,
              history,
            )
            const stepBudget = Math.min((c.timeoutMs ?? 280) + 20, 300)
            const current = () =>
              !cancel.aborted &&
              states.get(agent) === state &&
              version(c) === revision &&
              collectMs + (Date.now() - started) < stepBudget
            if (current() && c.mode === 'suggest') {
              if (history.invalidated?.length) {
                // A slow event log cannot hold up the host or mutate a later turn.
                let timer: ReturnType<typeof setTimeout> | undefined
                const deadline = new Promise<void>((resolve) => {
                  timer = setTimeout(
                    () => {
                      state.active?.abort()
                      state.pending = true
                      resolve()
                    },
                    Math.max(0, started + stepBudget - collectMs - Date.now()),
                  )
                })
                try {
                  await Promise.race([
                    state.history.invalidate(history.invalidated, current),
                    deadline,
                  ])
                } finally {
                  clearTimeout(timer)
                }
              }
              for (const item of items)
                if (current() && item.ttl_ms > Date.now() - started) {
                  const injected = state.history.inject(
                    agent,
                    item,
                    revision,
                    started,
                  )
                  if (
                    injected &&
                    state.history.admit(
                      item.decision_id,
                      injected.id,
                      current() &&
                        injected.source.kind === 'devcontext' &&
                        injected.source.validUntil > Date.now(),
                    )
                  ) {
                    messages.push(injected)
                    acknowledge(
                      c,
                      item.decision_id,
                      'received',
                      stopping.signal,
                    )
                  }
                }
              state.recheckAt = started + 5000
              if (
                run === invoke &&
                history.ids.length &&
                history.invalidated === undefined
              )
                state.pending = true
            }
          } finally {
            state.active = undefined
          }
        }
      }
    } catch {
      if (state) state.pending = true
    }
    return { ...decision, messages }
  })
}
