import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { readFileSync, writeFileSync } from 'node:fs'

export function installed(t, c) {
  const { root, home } = c
  const port = Number(process.env.DEVCONTEXT_TEST_PORT)
  const bin = process.env.DEVCONTEXT_DSH_BIN
  if (!bin) return
  assert.ok(Number.isInteger(port) && port > 0 && port < 65536)
  const env = {
    DSH_HOME: join(home, 'profile'),
    DEVCONTEXT_TEST_HOME: home,
    PATH: process.env.PATH,
    HOME: home,
    USERPROFILE: home,
    TEMP: home,
    TMP: home,
    SystemRoot: process.env.SystemRoot,
    APPDATA: home,
    LOCALAPPDATA: home,
    NO_PROXY: '127.0.0.1',
  }
  const call = (...args) =>
    execFileSync(process.execPath, [bin, ...args], {
      cwd: root,
      env,
      encoding: 'utf8',
      timeout: 90000,
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    })
  const version = call('--version').trim()
  assert.equal(version, '0.3.0-rc.4')
  const path = join(home, 'acceptance.yml')
  const capture = join(home, 'capture.jsonl')
  const plugin = (p) =>
    fileURLToPath(new URL(p, import.meta.url)).replaceAll('\\', '/')
  let previous
  for (const enabled of [true, false]) {
    const entries = [
      {
        id: 'local-probe',
        name: plugin('./installed-probe.mjs'),
        config: { home, port },
      },
    ]
    if (enabled)
      entries.unshift({
        id: 'devcontext',
        name: plugin('../dist/index.js'),
        config: { ...c, receipts: 'live' },
      })
    writeFileSync(
      path,
      JSON.stringify([
        {
          id: 'agent-default-model',
          config: { provider: 'dc-local', model: 'local' },
        },
        { id: 'llm-deepseek', disabled: true },
        { id: 'llm-deepseek-account', disabled: true },
        { insert: entries },
      ]),
    )
    writeFileSync(capture, '')
    call('headless', '--patch', path, 'offline fixture')
    const log = readFileSync(capture, 'utf8')
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line))
    const counts = JSON.parse(
      execFileSync(c.cli, ['audit', 'summary', '--repo', c.repo], {
        cwd: root,
        env: { ...env, DEVCONTEXT_HOME: home },
        encoding: 'utf8',
      }),
    )
    t.diagnostic(JSON.stringify({ version, enabled, log, counts }))
    assert.ok(log.some((r) => r.failure))
    const requests = log.filter((r) => r.total)
    const last = (phase) => requests.filter((r) => r.phase === phase).at(-1)
    if (enabled) {
      // Ignore single-message housekeeping requests. Check every main step,
      // including the very first one after the simulated tool failure.
      for (const r of requests.filter((r) => r.total > 1 && r.phase > 0)) {
        assert.deepEqual(r.recall, [[], ['caution'], ['apply'], []][r.phase])
      }
      assert.deepEqual(last(1).recall, ['caution'])
      assert.deepEqual(last(2).recall, ['apply'])
      assert.equal(last(3).markers, 2)
      assert.ok(
        requests.filter((r) => r.phase === 3).every((r) => !r.recall.length),
      )
      assert.ok(counts.Real.received > 0 && counts.Real.exposed > 0)
      assert.equal(counts.Real.adopted, undefined)
      assert.deepEqual(counts.Replay, {})
      previous = counts
    } else {
      assert.ok(requests.every((r) => !r.recall.length && !r.markers))
      assert.deepEqual(counts, previous)
    }
    assert.deepEqual(last(3).recall, [])
  }
}
