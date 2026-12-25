import type { Context } from '@deepseek-ai/cordis'
import type { Agent } from '@deepseek-ai/dsh-agent'
import type {} from '@deepseek-ai/dsh-tools'
import { createUserMessage } from '@deepseek-ai/dsh-llm'
import {
  invoke,
  relevant,
  render,
  request,
  validate,
  version,
  type Config,
} from './bridge.js'

declare module '@deepseek-ai/dsh-llm' {
  interface MessageSourceMap {
    devcontext: {
      kind: 'devcontext'
      form: 'recall'
      version: string
      validUntil: number
    }
  }
}

export const name = 'devcontext'
export const inject = ['tools']
interface State {
  epoch: number
  pending: boolean
  revision: string
  active?: AbortController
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
      const state = states.get(a)
      if (!result.isError) {
        if (state) {
          state.active?.abort()
          states.delete(a)
        }
        return
      }
      if (
        !relevant(c, result.error.message) &&
        !result.content.some((b) => b.type === 'text' && relevant(c, b.text))
      )
        return
      const revision = version(c)
      if (state?.revision === revision) return
      state?.active?.abort()
      states.set(a, { epoch: (state?.epoch ?? 0) + 1, pending: true, revision })
    } catch {
      states.delete(a)
    }
  })
  ctx.on('agent/pre-step', async ({ agent, signal }, next) => {
    const decision = await next()
    if (decision.kind !== 'enter') return decision
    // DSH claims its inbox before pre-step. Recheck our queued messages
    // at the later boundary actually admitting them to the model.
    const messages = decision.messages.filter((m) => {
      if (m.source.kind !== 'devcontext') return true
      try {
        return (
          states.has(agent) &&
          m.source.validUntil > Date.now() &&
          m.source.version === version(c) &&
          !signal.aborted &&
          !stopping.signal.aborted
        )
      } catch {
        return false
      }
    })
    const state = states.get(agent)
    try {
      if (
        state &&
        !state.active &&
        !signal.aborted &&
        !stopping.signal.aborted
      ) {
        const revision = version(c)
        if (state.pending || revision !== state.revision) {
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
            const items = await run(
              c,
              request(c, 'dsh', agent.id, state.epoch),
              cancel,
            )
            if (
              items.length &&
              !cancel.aborted &&
              states.get(agent) === state &&
              version(c) === revision
            ) {
              agent.inject(
                createUserMessage({
                  content: [{ type: 'text', text: render(items) }],
                  source: {
                    kind: 'devcontext',
                    form: 'recall',
                    version: revision,
                    validUntil:
                      started + Math.min(...items.map((i) => i.ttl_ms)),
                  },
                }),
              )
            }
          } finally {
            state.active = undefined
          }
        }
      }
    } catch {
      states.delete(agent)
    }
    return { ...decision, messages }
  })
}
