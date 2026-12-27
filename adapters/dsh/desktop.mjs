// Project binding for DeepSeek Harness desktop. Load only operator-owned files.
import { readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { join, isAbsolute, relative } from 'node:path'
import { register } from './dist/index.js'
import { invoke } from './dist/bridge.js'
export const name = 'devcontext'
export const inject = ['tools', 'workingDirectory']
export function apply(ctx, options) {
  const adapter = options?.adapter ?? process.env.DEVCONTEXT_DSH_ADAPTER
  if (typeof adapter !== 'string' || !isAbsolute(adapter)) return
  const c = JSON.parse(readFileSync(adapter, 'utf8'))
  if (c.mode === 'off') return
  const root = realpathSync.native(c.root)
  const bound = (agent) => {
    try {
      if (!agent?.session || ctx.workingDirectory.host(agent.session))
        return false
      const cwd = ctx.workingDirectory.get(agent.session)
      return (
        typeof cwd === 'string' &&
        isAbsolute(cwd) &&
        relative(root, cwd) === '' &&
        relative(root, realpathSync.native(cwd)) === ''
      )
    } catch {
      return false
    }
  }
  const local = {
    effect: (fn) => ctx.effect(fn),
    on(event, fn) {
      if (event === 'tools/result')
        return ctx.on(event, (exec, res) => {
          if (
            !exec.agent ||
            exec.host ||
            !/^(pwsh|bash|shell|test)$/i.test(exec.name) ||
            !bound(exec.agent)
          )
            return
          // A foreground process may exit nonzero while the host tool itself
          // completed normally. Only its structured exit and output can signal
          // a failure. Never treat command text or a successful echo as one.
          const v = res.value
          if (
            !res.isError &&
            v?.kind === 'foreground' &&
            Number.isInteger(v.exitCode) &&
            v.exitCode !== 0 &&
            v.timedOut === false &&
            v.aborted === false &&
            !v.stopped
          ) {
            const content = [v.stdout?.text, v.stderr?.text]
              .filter((t) => typeof t === 'string')
              .map((text) => ({ type: 'text', text }))
            return fn(exec, { isError: true, error: { message: '' }, content })
          }
          if (v?.timedOut || v?.aborted || v?.stopped) return
          return fn(exec, res)
        })
      if (event === 'agent/pre-step')
        return ctx.on(event, (ev, next) =>
          bound(ev.agent) ? fn(ev, next) : next(),
        )
      return ctx.on(event, (ev, ...args) =>
        bound(ev.agent) ? fn(ev, ...args) : undefined,
      )
    },
  }
  register(local, c, invoke)
  // Record only the local lifecycle, without session identifiers or contents.
  const state = (stage) => {
    try {
      writeFileSync(
        join(c.home, 'plugin-status.json'),
        JSON.stringify({
          stage,
          at: new Date().toISOString(),
          mode: c.mode,
          repo: c.repo,
          revision: 'bundle-0.3.2',
          pid: process.pid,
        }) + '\n',
      )
    } catch {}
  }
  state('loaded')
  ctx.effect(() => () => state('unloaded'))
}
