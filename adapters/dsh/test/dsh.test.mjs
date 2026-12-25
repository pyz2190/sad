import test from 'node:test'
import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { config, fake } from './support.mjs'
import { probe } from './loop.mjs'
import { register } from '../dist/index.js'

test('Cordis AgentLoop: tools/result -> CLI -> agent.inject -> captured model input', async (t) => {
  const c = config(t)
  let scenario = 'caution'
  const p = await probe(t, c, (...args) => fake(scenario)(...args))
  assert.deepEqual(await p.step('read'), [])
  assert.equal(p.calls.length, 0)
  assert.match(
    (await p.step('bash'))[0],
    /DevContext caution.*runtime.db_engine/,
  )
  assert.deepEqual(p.errors.at(-1), ['bash', c.signature])
  assert.deepEqual(await p.step('bash'), [])
  assert.equal(p.calls.length, 1)
  writeFileSync(join(c.home, 'context.json'), 'postgres')
  scenario = 'apply'
  assert.match((await p.step())[0], /DevContext apply.*payment.retry/)
  writeFileSync(join(c.home, 'context.json'), 'mysql')
  scenario = 'empty'
  assert.deepEqual(await p.step(), [])
  assert.deepEqual(
    p.calls.map((c) => c.epoch),
    [1, 2, 3],
  )
  t.diagnostic(
    JSON.stringify({
      tool: p.errors[1],
      calls: p.calls,
      modelRequests: p.requests.length,
    }),
  )
})

test('cancellation, unload, next once, stale inbox and task isolation', async (t) => {
  const c = config(t)
  for (const mode of ['off', 'observe', 'suggest']) {
    const hooks = {}
    let dispose,
      attempts = 0
    const ctx = {
      on: (name, handler) => (hooks[name] = handler),
      effect: (f) => {
        dispose = f()
      },
    }
    register(ctx, { ...c, mode }, async (conf, req, signal) => {
      attempts++
      if (mode === 'observe') return fake('caution')(conf, req, signal)
      return fake('timeout')(conf, req, signal)
    })
    if (mode === 'off') {
      assert.deepEqual(hooks, {})
      continue
    }
    let next = 0
    const agent = { id: 'a', inject: () => assert.fail('unexpected injection') }
    const ac = new AbortController()
    const signal = ac.signal
    hooks['tools/result'](
      { name: 'bash', agent, signal },
      { isError: true, error: { message: c.signature }, content: [] },
    )
    const enter = (a) =>
      hooks['agent/pre-step']({ agent: a, signal }, async () => {
        next++
        return {
          kind: 'enter',
          messages: [{ source: { kind: 'devcontext', validUntil: 0 } }],
        }
      })
    assert.deepEqual((await enter({ ...agent, id: 'b' })).messages, [])
    assert.equal(attempts, 0)
    const running = enter(agent)
    if (mode === 'suggest') {
      await new Promise((r) => setTimeout(r, 25))
      dispose()
      ac.abort()
    }
    assert.deepEqual((await running).messages, [])
    assert.equal(attempts, 1)
    assert.equal(next, 2)
    dispose()
  }
})
