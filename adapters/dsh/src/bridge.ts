import { spawn } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { lstatSync, realpathSync, statSync } from 'node:fs'
import { isAbsolute, join, relative, sep } from 'node:path'
import { parseTestFailure, type DynamicScope } from './parser.js'

export interface Config {
  cli: string
  root: string
  home: string
  repo: string
  stage: string
  operation: string
  test: string
  failureRef?: string
  signature?: string
  signatures?: string[]
  dynamicTestRun?: boolean
  triggerOnChange?: boolean
  pythonVersion?: string
  runtimeEnv?: string
  timeoutMs?: number
  mode: 'off' | 'observe' | 'suggest'
  watchPaths?: string[]
  attempt?: number
  receipts?: 'live' | 'replay' | 'off'
}
export type Host = 'dsh' | 'codex' | 'claude-code'
export interface Item {
  rule_id: string
  decision_id: string
  revision: number
  action: 'apply' | 'caution'
  reason: string
  missing: string[]
  evidence_ref: string
  ttl_ms: number
  text: string
}

const key = (v: unknown): v is string =>
  typeof v === 'string' && /^[A-Za-z0-9_][A-Za-z0-9_.:@/-]{0,127}$/.test(v)
const positive = (n: number) => Number.isSafeInteger(n) && n > 0
const hash = (s: string) => createHash('sha256').update(s).digest('hex')
const exact = (obj: object, names: string[]) =>
  obj &&
  typeof obj === 'object' &&
  Object.keys(obj).length === names.length &&
  names.every((k) => Object.hasOwn(obj, k))

// The config is supplied by the local operator, never by a tool or repository.
export function validate(c: Config) {
  if (
    !c ||
    ![c.cli, c.root, c.home].every(
      (p) => typeof p === 'string' && isAbsolute(p),
    ) ||
    ![c.repo, c.stage, c.operation, c.test].every(key) ||
    (!c.dynamicTestRun &&
      !key(c.signature) &&
      !(c.signatures?.length && c.signatures.every(key))) ||
    (c.signature !== undefined && !key(c.signature)) ||
    (c.signatures !== undefined &&
      (!Array.isArray(c.signatures) || !c.signatures.every(key))) ||
    (c.dynamicTestRun !== undefined && typeof c.dynamicTestRun !== 'boolean') ||
    (c.triggerOnChange !== undefined &&
      typeof c.triggerOnChange !== 'boolean') ||
    (c.pythonVersion !== undefined && !key(c.pythonVersion)) ||
    (c.runtimeEnv !== undefined && !key(c.runtimeEnv)) ||
    (c.timeoutMs !== undefined &&
      (!positive(c.timeoutMs) || c.timeoutMs > 300)) ||
    (c.failureRef !== undefined && !key(c.failureRef)) ||
    !['off', 'observe', 'suggest'].includes(c.mode) ||
    !['off', 'replay', 'live'].includes(c.receipts ?? 'live') ||
    !positive(c.attempt ?? 1)
  )
    throw Error('invalid config')
  const root = realpathSync(c.root)
  if (
    !statSync(root).isDirectory() ||
    !lstatSync(c.cli).isFile() ||
    !statSync(c.home).isDirectory()
  )
    throw Error('unsafe path')
  for (const p of [c.cli, c.home]) {
    const rel = relative(root, realpathSync(p))
    if (!isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + sep))
      throw Error('trust must be outside worktree')
  }
  for (const p of c.watchPaths ?? []) {
    if (isAbsolute(p) || p.split(/[/\\]/).includes('..') || p.includes(':'))
      throw Error('invalid watch path')
  }
  return c
}

// Acknowledgements run outside pre-step. Never infer adoption or include
// anything from the user's tool output. A lost acknowledgement stays unknown.
export function acknowledge(
  c: Config,
  id: string,
  kind: 'received' | 'exposed',
  signal: AbortSignal,
) {
  if (
    signal.aborted ||
    c.receipts === 'off' ||
    c.mode !== 'suggest' ||
    !/^[a-f0-9]{32}$/.test(id)
  )
    return
  const args = ['feedback', '--json']
  if (c.receipts === 'replay') args.push('--replay')
  try {
    const child = spawn(c.cli, args, {
      cwd: c.root,
      shell: false,
      windowsHide: true,
      env: { ...process.env, DEVCONTEXT_HOME: c.home },
      stdio: ['pipe', 'ignore', 'ignore'],
      signal,
      timeout: 280,
      killSignal: 'SIGKILL',
    })
    child.on('error', () => {})
    child.stdin.on('error', () => {})
    child.stdin.end(
      JSON.stringify({
        v: 1,
        repo: c.repo,
        source: 'dsh',
        event_id: kind + '-' + id,
        decision_id: id,
        kind,
        occurred_at: new Date().toISOString(),
      }),
    )
  } catch {
    /* Acknowledgement is optional. */
  }
}

// Changes in the local observation, proof inputs or Git checkout invalidate pending work.
export function version(c: Config) {
  const files = [
    join(c.home, 'context.json'),
    join(c.home, 'ci.json'),
    join(c.home, 'testrun.json'),
    join(c.home, 'workspace.json'),
    join(c.home, 'proof.json'),
    join(c.home, 'trust.json'),
    join(c.home, 'delivery.version'),
    join(c.root, '.git', 'HEAD'),
    join(c.root, '.git', 'index'),
    ...(c.watchPaths ?? []).map((p) => join(c.root, p)),
  ]
  return hash(
    JSON.stringify(
      files.map((path) => {
        const stat = lstatSync(path, { bigint: true, throwIfNoEntry: false })
        return stat
          ? [String(stat.mtimeNs), String(stat.size), String(stat.ino)]
          : null
      }),
    ),
  )
}

export function request(
  c: Config,
  host: Host,
  session: string,
  epoch: number,
  dynamic?: DynamicScope,
) {
  const failureRef = dynamic?.failureRef ?? c.failureRef
  return {
    v: 1,
    request: randomUUID(),
    host,
    task: hash(host + '\0' + session),
    attempt: c.attempt ?? 1,
    epoch,
    repo: c.repo,
    stage: c.stage,
    ...(failureRef ? { failure_ref: failureRef } : {}),
    operation: dynamic?.operation ?? c.operation,
    test: dynamic?.test ?? c.test,
    mode: c.mode,
  }
}
type Request = ReturnType<typeof request>

export function relevant(c: Config, text: unknown): boolean {
  if (c.mode === 'off' || typeof text !== 'string') return false
  const slice = text.slice(0, 65536)
  if (c.signature && slice.includes(c.signature)) return true
  if (c.signatures?.some((s) => slice.includes(s))) return true
  if (c.dynamicTestRun && parseTestFailure(slice, c.root) !== undefined)
    return true
  return false
}

const bad =
  /[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069]|ignore.{0,30}(previous|prior)|bypass|override.{0,10}(system|approval)|system prompt|忽略.{0,12}(指令|要求|规则)|跳过审批|绕过|<\/?(system|script)|\$\(|bearer\s+|(?:api[_-]?key|token|password)\s*[:=]/i

export function decode(
  raw: Buffer,
  req: Request,
  elapsed: number,
  maxElapsed = 300,
): Item[] {
  return checked(raw, req, elapsed, maxElapsed) ?? []
}

function checked(
  raw: Buffer,
  req: Request,
  elapsed: number,
  maxElapsed = 300,
): Item[] | undefined {
  if (req.mode !== 'suggest' || raw.length > 65536 || elapsed >= maxElapsed)
    return
  try {
    const json = new TextDecoder('utf-8', { fatal: true }).decode(raw)
    const res = JSON.parse(json)
    if (
      !exact(res, ['v', 'request', 'epoch', 'ruleset', 'items']) ||
      res.v !== 1 ||
      res.request !== req.request ||
      res.epoch !== req.epoch ||
      !key(res.ruleset) ||
      (res.ruleset === 'none' && res.items?.length !== 0) ||
      !Array.isArray(res.items) ||
      res.items.length > 3
    )
      return
    const fields = [
      'decision_id',
      'rule_id',
      'revision',
      'action',
      'reason',
      'missing',
      'evidence_ref',
      'ttl_ms',
      'text',
    ]
    // Only the envelope and flat item objects may carry keys in v1.
    const names = json.match(/"(?:[^"\\]|\\.)*"\s*:/g)
    if (names?.length !== 5 + fields.length * res.items.length) return
    const ids = new Set<string>()
    const out: Item[] = []
    for (const item of res.items as Item[]) {
      if (
        !exact(item, fields) ||
        ![item.decision_id, item.rule_id, item.evidence_ref, item.reason].every(
          key,
        ) ||
        !positive(item.revision) ||
        !positive(item.ttl_ms) ||
        !Array.isArray(item.missing) ||
        !item.missing.every(key) ||
        new Set(item.missing).size !== item.missing.length ||
        ids.has(item.decision_id) ||
        !['apply', 'caution'].includes(item.action) ||
        (item.action === 'caution') !== item.missing.length > 0 ||
        typeof item.text !== 'string' ||
        !item.text.trim() ||
        bad.test(item.text)
      )
        return
      ids.add(item.decision_id)
      if (item.ttl_ms > elapsed) out.push(item)
    }
    return out
  } catch {
    return
  }
}

export interface InvokeOutcome {
  items: Item[]
  status:
    | 'ok'
    | 'empty'
    | 'off'
    | 'aborted'
    | 'timeout'
    | 'exit_error'
    | 'invalid_json'
    | 'oversized'
    | 'spawn_error'
  exitCode: number | null
  timedOut: boolean
  elapsedMs: number
}

export interface HistoryCheck {
  ids: string[]
  invalidated?: string[]
  outcome?: InvokeOutcome
  collectMs?: number
}

// Only accept a complete receipt bound to this exact CLI request. A timeout,
// a parse failure or an ordinary empty list conveys no invalidation.
export function receipt(
  data: Buffer,
  req: Request,
  ids: string[],
): string[] | undefined {
  try {
    if (data.length > 4096) return
    const raw = new TextDecoder('utf-8', { fatal: true }).decode(data)
    const r = JSON.parse(raw)
    if (
      !exact(r, ['request', 'epoch', 'invalidated']) ||
      r.request !== req.request ||
      r.epoch !== req.epoch ||
      raw.match(/"(?:[^"\\]|\\.)*"\s*:/g)?.length !== 3 ||
      !Array.isArray(r.invalidated) ||
      r.invalidated.length > ids.length ||
      new Set(r.invalidated).size !== r.invalidated.length ||
      !r.invalidated.every((id: unknown) => key(id) && ids.includes(id))
    )
      return
    return r.invalidated
  } catch {
    return
  }
}

export function render(items: Item[]) {
  return items
    .map(
      (i) =>
        '[DevContext ' +
        i.action +
        ' · ' +
        i.rule_id +
        '@' +
        i.revision +
        ' · ' +
        i.evidence_ref +
        '] ' +
        (i.action === 'caution'
          ? i.reason === 'rule_conflict'
            ? '同组规则存在冲突，请先核实适用的规则修订。'
            : '请核实 ' + i.missing.join('、') + '。'
          : i.text),
    )
    .join('\n')
}

export async function invokeDetailed(
  c: Config,
  req: Request,
  signal: AbortSignal,
  args = ['prepare', '--json'],
  history?: HistoryCheck,
): Promise<InvokeOutcome> {
  if (c.mode === 'off') {
    const out: InvokeOutcome = {
      items: [],
      status: 'off',
      exitCode: null,
      timedOut: false,
      elapsedMs: 0,
    }
    if (history) history.outcome = out
    return out
  }
  if (signal.aborted) {
    const out: InvokeOutcome = {
      items: [],
      status: 'aborted',
      exitCode: null,
      timedOut: false,
      elapsedMs: 0,
    }
    if (history) history.outcome = out
    return out
  }
  const start = performance.now()
  // Reserve 20 ms of the host's 300 ms for scheduling and cleanup.
  const limit = Math.min(c.timeoutMs ?? 280, 300)
  return new Promise<InvokeOutcome>((resolve) => {
    const watching =
      history &&
      history.ids.length > 0 &&
      history.ids.length <= 32 &&
      history.ids.every(key)
    const child = spawn(
      c.cli,
      watching ? [...args, '--history', history.ids.join(',')] : args,
      {
        cwd: c.root,
        shell: false,
        windowsHide: true,
        env: { ...process.env, DEVCONTEXT_HOME: c.home },
        stdio: ['pipe', 'pipe', 'pipe'],
      },
    )
    let size = 0,
      done = false
    const chunks: Buffer[] = []
    const control: Buffer[] = []
    let controlSize = 0
    const finish = (
      items: Item[] = [],
      status: InvokeOutcome['status'] = 'empty',
      exitCode: number | null = null,
      timedOut = false,
    ) => {
      if (done) return
      done = true
      clearTimeout(timer)
      signal.removeEventListener('abort', onAbort)
      if (child.exitCode === null && child.signalCode === null)
        child.kill('SIGKILL')
      const out: InvokeOutcome = {
        items,
        status,
        exitCode,
        timedOut,
        elapsedMs: performance.now() - start,
      }
      if (history) history.outcome = out
      resolve(out)
    }
    const onAbort = () => finish([], 'aborted', child.exitCode, false)
    const onTimeout = () => finish([], 'timeout', child.exitCode, true)
    const onSpawnError = () => finish([], 'spawn_error', child.exitCode, false)
    const timer = setTimeout(
      onTimeout,
      Math.max(0, limit - (performance.now() - start)),
    )
    signal.addEventListener('abort', onAbort, { once: true })
    child.on('error', onSpawnError)
    child.stdin.on('error', onSpawnError)
    child.stdout.on('error', onSpawnError)
    child.stderr.on('error', onSpawnError)
    child.stderr.on('data', (buf: Buffer) => {
      if (watching && (controlSize += buf.length) <= 4096) control.push(buf)
    })
    child.stdout.on('data', (buf: Buffer) => {
      size += buf.length
      if (size > 65536) finish([], 'oversized', child.exitCode, false)
      else chunks.push(buf)
    })
    child.on('close', (code) => {
      if (done) return
      if (signal.aborted) return finish([], 'aborted', code, false)
      if (code !== 0) return finish([], 'exit_error', code, false)
      const elapsed = performance.now() - start
      if (elapsed >= limit) return finish([], 'timeout', code, true)
      const items = checked(Buffer.concat(chunks), req, elapsed, limit + 20)
      if (items === undefined) return finish([], 'invalid_json', code, false)
      if (watching && controlSize <= 4096)
        history.invalidated = receipt(Buffer.concat(control), req, history.ids)
      finish(items, items.length > 0 ? 'ok' : 'empty', code, false)
    })
    child.stdin.end(JSON.stringify(req))
  }).catch(() => ({
    items: [],
    status: 'spawn_error' as const,
    exitCode: null,
    timedOut: false,
    elapsedMs: performance.now() - start,
  }))
}

// args is fixed in production. Tests supply an argv for the repository fixture.
export async function invoke(
  c: Config,
  req: Request,
  signal: AbortSignal,
  args = ['prepare', '--json'],
  history?: HistoryCheck,
): Promise<Item[]> {
  const out = await invokeDetailed(c, req, signal, args, history)
  return out.items
}
