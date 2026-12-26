import { mkdtempSync, mkdirSync, rmSync, readFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { invoke } from '../dist/bridge.js'
export function config(t) {
  const home = mkdtempSync(join(tmpdir(), 'devcontext-adapter-'))
  const root = join(home, 'checkout')
  mkdirSync(root)
  t.after(() => rmSync(home, { recursive: true, force: true, maxRetries: 4 }))
  return {
    cli: process.execPath,
    root,
    home,
    repo: 'checkout',
    attempt: 2,
    stage: 'fix_ci',
    operation: 'charge',
    test: 'lock',
    signature: 'CHECKOUT_LOCK_CONTENTION',
    failureRef: 'ci-run7-job3-a2',
    mode: 'suggest',
    receipts: 'replay',
    watchPaths: ['go.mod', 'service/payment/charge.go'],
  }
}
export const fixture = fileURLToPath(
  new URL('../../fixture-cli.mjs', import.meta.url),
)
export const fake = (scenario) => (c, req, signal) =>
  invoke(c, req, signal, [fixture, scenario])
export const samples = (host) =>
  JSON.parse(
    readFileSync(
      new URL('../../' + host + '/events.json', import.meta.url),
      'utf8',
    ),
  )
