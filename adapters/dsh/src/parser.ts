import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  writeFileSync,
} from 'node:fs'
import { isAbsolute, join, relative, resolve, sep } from 'node:path'
import type { Config } from './bridge.js'

export interface ParsedFailure {
  framework: 'pytest' | 'unittest' | 'go_test' | 'python'
  testNode?: string
  errorType?: string
  errorSignature?: string
  tracebackPaths: string[]
}

export interface DynamicScope {
  operation: string
  test: string
  failureRef: string
}

const KEY_RE = /^[A-Za-z0-9_][A-Za-z0-9_.:@/-]{0,127}$/

function sanitizeKey(raw: string | undefined, maxLen = 96): string | undefined {
  if (!raw) return undefined
  let s = raw
    .trim()
    .replace(/[^A-Za-z0-9_.:@/-]+/g, '_')
    .replace(/^[^A-Za-z0-9_]+/, '')
    .replace(/_+/g, '_')
    .slice(0, maxLen)
  if (!s || !KEY_RE.test(s)) return undefined
  return s
}

function resolveInsideRoot(full: string, rootReal: string): string | undefined {
  if (!existsSync(full)) return undefined
  const st = lstatSync(full)
  if (!st.isFile() || st.isSymbolicLink()) return undefined
  const fileReal = realpathSync(full)
  const rel = relative(rootReal, fileReal)
  if (!rel || isAbsolute(rel) || rel === '..' || rel.startsWith('..' + sep)) {
    return undefined
  }
  const posix = rel.split(sep).join('/')
  if (
    posix.startsWith('.git/') ||
    posix.includes('..') ||
    posix.includes(':')
  ) {
    return undefined
  }
  return posix
}

function normalizeRepoPath(
  candidate: string,
  repoRoot: string,
): string | undefined {
  if (!candidate || candidate.includes('\0')) return undefined
  const clean = candidate.trim().replace(/^["']|["']$/g, '')
  if (!clean) return undefined
  try {
    const rootReal = realpathSync(repoRoot)
    const direct = resolveInsideRoot(
      isAbsolute(clean) ? resolve(clean) : resolve(rootReal, clean),
      rootReal,
    )
    if (direct) return direct
    // Map installed Python packages
    // back to tracked source layouts (root, lib/, src/, packages/) safely.
    const posixClean = clean.replace(/\\/g, '/')
    const marker =
      posixClean.match(/(?:^|.*\/)(?:site-packages|dist-packages)\/(.+)$/) ??
      posixClean.match(/(?:^|.*\/)testbed\/(.+)$/)
    if (marker && marker[1] && !marker[1].includes('..')) {
      const sub = marker[1]
      for (const base of [
        rootReal,
        join(rootReal, 'lib'),
        join(rootReal, 'src'),
        join(rootReal, 'packages'),
      ]) {
        const mapped = resolveInsideRoot(resolve(base, sub), rootReal)
        if (mapped) return mapped
      }
    }
    return undefined
  } catch {
    return undefined
  }
}

function normalizeSignature(detail: string | undefined): string | undefined {
  if (!detail) return undefined
  const stripped = detail
    .replace(/0x[0-9a-fA-F]+/g, 'HEX')
    .replace(/['"][^'"]{1,80}['"]/g, 'STR')
    .replace(/\b\d+\b/g, 'N')
    .toLowerCase()
  return sanitizeKey(stripped, 64)
}

/**
 * Deterministically extracts structured test failure signals from tool output.
 * Runs only on host-observed tool errors; never trusts model-authored claims.
 */
export function parseTestFailure(
  rawText: unknown,
  repoRoot: string,
): ParsedFailure | undefined {
  if (typeof rawText !== 'string' || !rawText.trim()) return undefined
  const text = rawText.slice(0, 65536)

  let framework: ParsedFailure['framework'] | undefined
  let testNode: string | undefined
  let errorType: string | undefined
  let errorSignature: string | undefined

  // 1. Detect framework & failing test node.
  const pytestFail = text.match(/^(?:FAILED|ERROR)\s+([^\s]+::[^\s]+)/m)
  if (pytestFail) {
    framework = 'pytest'
    testNode = sanitizeKey(pytestFail[1], 120)
  } else if (
    /\bpytest\b|===\s*FAILURES\s*===|short test summary info/i.test(text)
  ) {
    framework = 'pytest'
    const header = text.match(/^_{3,}\s+([A-Za-z0-9_.\[\]-]+)\s+_{3,}$/m)
    if (header) testNode = sanitizeKey(header[1], 120)
  }

  if (!framework) {
    const unittestFail = text.match(
      /^(?:FAIL|ERROR):\s+([A-Za-z0-9_]+)\s+\(([^)]+)\)/m,
    )
    if (unittestFail) {
      framework = 'unittest'
      testNode = sanitizeKey(`${unittestFail[2]}.${unittestFail[1]}`, 120)
    }
  }

  if (!framework) {
    const goFail = text.match(/^--- FAIL:\s+([A-Za-z0-9_/-]+)/m)
    if (goFail) {
      framework = 'go_test'
      testNode = sanitizeKey(goFail[1], 120)
    }
  }

  // 2. Detect Python exception type and message signature.
  const excMatches = [
    ...text.matchAll(
      /^(?:E\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\.)*([A-Z][A-Za-z0-9_]*(?:Error|Exception|Warning|Exit|Failure))(?::\s*(.+))?$/gm,
    ),
  ]
  if (excMatches.length > 0) {
    const last = excMatches[excMatches.length - 1]
    errorType = sanitizeKey(last[1], 64)
    errorSignature = normalizeSignature(last[2])
    if (!framework && /Traceback \(most recent call last\):/.test(text)) {
      framework = 'python'
    }
  }

  if (!framework) return undefined

  // 3. Extract in-repo traceback paths safely.
  const pathSet = new Set<string>()
  const addPath = (p: string) => {
    const norm = normalizeRepoPath(p, repoRoot)
    if (norm) pathSet.add(norm)
  }
  for (const m of text.matchAll(/File "([^"\n]+)", line \d+/g)) {
    addPath(m[1])
  }
  for (const m of text.matchAll(
    /^([A-Za-z0-9_./\\-]+\.(?:py|go|ts|js)):(?:\d+):/gm,
  )) {
    addPath(m[1])
  }
  if (testNode && testNode.includes('::')) {
    addPath(testNode.split('::')[0])
  }

  return {
    framework,
    testNode,
    errorType,
    errorSignature,
    tracebackPaths: [...pathSet].sort().slice(0, 16),
  }
}

function readSequence(file: string): number {
  try {
    const parsed = JSON.parse(readFileSync(file, 'utf8'))
    return Number.isSafeInteger(parsed?.sequence) && parsed.sequence > 0
      ? parsed.sequence
      : 0
  } catch {
    return 0
  }
}

function gitHeadFast(root: string): string | undefined {
  try {
    const sha = execFileSync(
      'git',
      ['-C', root, 'rev-parse', '--verify', 'HEAD'],
      {
        encoding: 'utf8',
        timeout: 85,
        windowsHide: true,
        stdio: ['ignore', 'pipe', 'ignore'],
      },
    ).trim()
    return /^[a-f0-9]{40}([a-f0-9]{24})?$/.test(sha) ? sha : undefined
  } catch {
    return undefined
  }
}

function atomicWriteJson(dest: string, value: unknown): void {
  const tmp = `${dest}.${process.pid}.${Date.now()}.tmp`
  writeFileSync(tmp, JSON.stringify(value, null, 2) + '\n', 'utf8')
  renameSync(tmp, dest)
}

export interface WorkspaceObservation {
  status: 'ok' | 'error'
  paths: string[]
}

// Missing files, excessive output and Git errors do not prove a clean worktree.
export function readWorkspaceChanges(c: Config): WorkspaceObservation {
  try {
    const raw = execFileSync(
      'git',
      [
        '-C',
        c.root,
        '-c',
        'core.fsmonitor=false',
        '--no-optional-locks',
        'diff',
        '--no-ext-diff',
        '--no-textconv',
        '--name-only',
        '-z',
        'HEAD',
        '--',
      ],
      {
        encoding: 'utf8',
        timeout: 90,
        maxBuffer: 65536,
        windowsHide: true,
        stdio: ['ignore', 'pipe', 'ignore'],
      },
    )
    const paths = raw.split('\0').filter(Boolean)
    if (
      paths.length > 16 ||
      paths.some(
        (p) => /[\x00-\x1f\x7f:]/.test(p) || normalizeRepoPath(p, c.root) !== p,
      )
    ) {
      return { status: 'error', paths: [] }
    }
    return { status: 'ok', paths: paths.sort() }
  } catch {
    return { status: 'error', paths: [] }
  }
}

function activeFailureRef(c: Config): string {
  try {
    const tr = JSON.parse(readFileSync(join(c.home, 'testrun.json'), 'utf8'))
    if (
      tr &&
      typeof tr.failure_ref === 'string' &&
      tr.repo === c.repo &&
      !tr.withdrawn &&
      typeof tr.expires_at === 'string' &&
      Date.parse(tr.expires_at) > Date.now()
    ) {
      return tr.failure_ref
    }
  } catch {
    /* Workspace-only mode uses stable workspace-state reference. */
  }
  return 'workspace-state'
}

export interface CollectResult {
  scope: DynamicScope
  collectMs: number
}

/**
 * Host-side trusted collector for dynamicTestRun mode (exception/test failure).
 * Writes strict testrun.json + workspace.json atomically into DEVCONTEXT_HOME
 * without spawning extra CLI processes, keeping total host wait within 300 ms.
 */
export function recordTestFailure(
  c: Config,
  parsed: ParsedFailure,
  obs?: WorkspaceObservation,
): CollectResult | undefined {
  const t0 = performance.now()
  const head = gitHeadFast(c.root)
  if (!head) return undefined

  const now = new Date()
  const expires = new Date(now.getTime() + 15 * 60 * 1000)
  const trSeq = readSequence(join(c.home, 'testrun.json')) + 1
  const wsSeq = readSequence(join(c.home, 'workspace.json')) + 1
  const operation = c.operation
  const testKey = c.test
  const digest = createHash('sha256')
    .update(
      JSON.stringify([
        head,
        parsed.framework,
        parsed.testNode ?? '',
        parsed.errorType ?? '',
        parsed.errorSignature ?? '',
        parsed.tracebackPaths,
      ]),
    )
    .digest('hex')
    .slice(0, 16)
  const failureRef = `local-${parsed.framework}-${digest}`

  mkdirSync(c.home, { recursive: true })
  atomicWriteJson(join(c.home, 'testrun.json'), {
    v: 1,
    repo: c.repo,
    failure_ref: failureRef,
    failure_revision: head,
    operation,
    test: testKey,
    framework: parsed.framework,
    ...(parsed.testNode ? { test_node: parsed.testNode } : {}),
    ...(parsed.errorType ? { error_type: parsed.errorType } : {}),
    ...(parsed.errorSignature
      ? { error_signature: parsed.errorSignature }
      : {}),
    ...(parsed.tracebackPaths.length
      ? { traceback_paths: parsed.tracebackPaths }
      : {}),
    sequence: trSeq,
    observed_at: now.toISOString(),
    expires_at: expires.toISOString(),
    withdrawn: false,
  })

  const changed = obs?.status === 'ok' ? obs.paths : []
  const singlePath = changed.length === 1 ? changed[0] : ''
  atomicWriteJson(join(c.home, 'workspace.json'), {
    v: 1,
    repo: c.repo,
    operation,
    test: testKey,
    runtime_db_engine: '',
    path: singlePath,
    stage: c.stage,
    ...(changed.length ? { changed_paths: changed } : {}),
    ...(obs?.status === 'ok' && changed.length === 0 ? { clean: true } : {}),
    ...(c.pythonVersion ? { runtime_python: c.pythonVersion } : {}),
    ...(c.runtimeEnv ? { runtime_env: c.runtimeEnv } : {}),
    sequence: wsSeq,
    observed_at: now.toISOString(),
    expires_at: expires.toISOString(),
    withdrawn: false,
  })

  return {
    scope: { operation, test: testKey, failureRef },
    collectMs: performance.now() - t0,
  }
}

/**
 * Updates ONLY trusted workspace.json for confirmed workspace edits or clean
 * reverts. Never writes testrun.json or mixes changed_paths into traceback_paths.
 * Never treats a git collection error as a clean workspace.
 */
export function recordWorkspaceChanges(
  c: Config,
  obs: WorkspaceObservation,
): CollectResult | undefined {
  if (obs.status !== 'ok') return undefined
  const t0 = performance.now()
  const valid = [
    ...new Set(
      obs.paths
        .map((p) => normalizeRepoPath(p, c.root))
        .filter((p): p is string => Boolean(p)),
    ),
  ].sort()

  const now = new Date()
  const expires = new Date(now.getTime() + 15 * 60 * 1000)
  const wsSeq = readSequence(join(c.home, 'workspace.json')) + 1
  const operation = c.operation
  const testKey = c.test
  const failureRef = activeFailureRef(c)

  mkdirSync(c.home, { recursive: true })
  atomicWriteJson(join(c.home, 'workspace.json'), {
    v: 1,
    repo: c.repo,
    operation,
    test: testKey,
    runtime_db_engine: '',
    path: valid.length === 1 ? valid[0] : '',
    stage: c.stage,
    ...(valid.length ? { changed_paths: valid } : { clean: true }),
    ...(c.pythonVersion ? { runtime_python: c.pythonVersion } : {}),
    ...(c.runtimeEnv ? { runtime_env: c.runtimeEnv } : {}),
    sequence: wsSeq,
    observed_at: now.toISOString(),
    expires_at: expires.toISOString(),
    withdrawn: false,
  })

  return {
    scope: { operation, test: testKey, failureRef },
    collectMs: performance.now() - t0,
  }
}
