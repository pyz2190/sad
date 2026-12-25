import { lstatSync, readFileSync, realpathSync } from 'node:fs'
import { isAbsolute, relative, sep } from 'node:path'
import {
  invoke,
  relevant,
  render,
  request,
  validate,
  version,
  type Config,
} from './bridge.js'

type HookHost = 'codex' | 'claude-code'
type Event = Record<string, unknown>

// A failure is a trigger only. Content and host claims never become facts.
export function mapEvent(host: HookHost, c: Config, e: Event) {
  if (
    !e ||
    typeof e.session_id !== 'string' ||
    !e.session_id.trim() ||
    e.session_id.length > 512 ||
    e.tool_name !== 'Bash' ||
    typeof e.cwd !== 'string' ||
    !isAbsolute(e.cwd) ||
    realpathSync(e.cwd) !== realpathSync(c.root)
  )
    return
  let text: unknown
  if (host === 'claude-code') {
    if (
      e.hook_event_name !== 'PostToolUseFailure' ||
      e.is_interrupt !== false ||
      e.permission_denied
    )
      return
    text = e.error
  } else {
    if (e.hook_event_name !== 'PostToolUse') return
    const r = e.tool_response
    // Some Codex releases provide only a string. This is a signal,
    // not proof of a nonzero exit, a CI job or a tool permission.
    if (typeof r === 'string') {
      if (
        e.exit_code !== undefined &&
        (!Number.isSafeInteger(e.exit_code) || e.exit_code === 0)
      )
        return
      if (/^(?:exit code:\s*|process exited with code\s+)0\b/im.test(r)) return
      text = r
    } else if (
      r &&
      typeof r === 'object' &&
      'exit_code' in r &&
      Number.isSafeInteger(r.exit_code) &&
      r.exit_code !== 0 &&
      'output' in r
    ) {
      text = r.output
    }
  }
  if (!relevant(c, text)) return
  const revision = version(c)
  return {
    revision,
    req: request(c, host, e.session_id, parseInt(revision.slice(0, 12), 16)),
  }
}

export async function replay(
  host: HookHost,
  c: Config,
  e: Event,
  run = invoke,
) {
  try {
    if (c.mode === 'off') return {}
    const event = mapEvent(host, validate(c), e)
    if (!event) return {}
    const items = await run(c, event.req, new AbortController().signal)
    if (!items.length || version(c) !== event.revision || c.mode !== 'suggest')
      return {}
    return {
      hookSpecificOutput: {
        hookEventName: e.hook_event_name,
        additionalContext: render(items),
      },
    }
  } catch {
    return {}
  }
}

async function readEvent() {
  const chunks: Buffer[] = []
  let size = 0
  const timer = setTimeout(() => process.stdin.destroy(), 300)
  try {
    for await (const buf of process.stdin) {
      size += buf.length
      if (size > 65536) throw Error('oversized event')
      chunks.push(buf)
    }
    return JSON.parse(
      new TextDecoder('utf-8', { fatal: true }).decode(Buffer.concat(chunks)),
    )
  } finally {
    clearTimeout(timer)
    process.stdin.destroy()
  }
}

export async function main(host: HookHost) {
  let result = {}
  try {
    const file = process.argv[2]
    if (!isAbsolute(file)) throw Error('absolute path required')
    const st = lstatSync(file)
    if (!st.isFile() || st.size > 16384) throw Error('unsafe config')
    const event = await readEvent()
    if (typeof event?.cwd !== 'string' || !isAbsolute(event.cwd))
      throw Error('missing cwd')
    const rel = relative(realpathSync(event.cwd), realpathSync(file))
    if (!isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + sep))
      throw Error('repository config')
    result = await replay(host, JSON.parse(readFileSync(file, 'utf8')), event)
  } catch {
    /* No logging of private tool output. */
  }
  process.stdout.write(JSON.stringify(result) + '\n')
}
