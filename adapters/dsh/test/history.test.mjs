import test from 'node:test'
import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { createUserMessage } from '@deepseek-ai/dsh-llm'
import { config, fake } from './support.mjs'
import { probe } from './loop.mjs'
import { receipt } from '../dist/bridge.js'

const own = (messages, form) =>
  messages.filter(
    (m) => m.source.kind === 'devcontext' && m.source.form === form,
  )
const user = (text) =>
  createUserMessage({
    source: { kind: 'user' },
    content: [{ type: 'text', text }],
  })

test('control receipts require request identity, unique known decisions and a complete record', () => {
  const req = { epoch: 2, request: 'r' }
  const good = { ...req, invalidated: ['d71'] }
  const read = (s) => receipt(Buffer.from(s), req, ['d71'])
  assert.deepEqual(read(JSON.stringify(good)), ['d71'])
  for (const bad of [
    { ...good, request: 'late' },
    { ...good, epoch: 3 },
    { ...good, invalidated: ['d99'] },
    { ...good, invalidated: ['d71', 'd71'] },
    { ...good, extra: true },
  ]) {
    assert.equal(read(JSON.stringify(bad)), undefined)
  }
  assert.equal(
    read('{"request":"bad","request":"r","epoch":2,"invalidated":["d71"]}'),
    undefined,
  )
  assert.equal(
    read('{"request" :"bad","request":"r","epoch":2,"invalidated":["d71"]}'),
    undefined,
  )
  assert.equal(read('timeout'), undefined)
})

test('late session reads cannot rewrite a subsequent request', async (t) => {
  const c = config(t)
  let invalid = false
  const p = await probe(t, c, async (config, req, signal, _, history) => {
    if (!invalid) return fake('apply')(config, req, signal)
    history.invalidated = ['d71']
    return []
  })
  await p.step('bash')
  const session = p.agent.session
  const read = session.readEvents.bind(session)
  let release
  const delay = new Promise((resolve) => {
    release = resolve
  })
  const mock = t.mock.method(session, 'readEvents', async (...args) => {
    await delay
    return read(...args)
  })
  invalid = true
  writeFileSync(join(c.home, 'workspace.json'), 'changed')
  const start = performance.now()
  try {
    await p.step()
    assert.ok(mock.mock.callCount() > 0)
    assert.ok(own(p.requests.at(-1), 'recall').length === 1)
  } finally {
    mock.mock.restore()
    release()
  }
  t.diagnostic(JSON.stringify({ slowHistoryStepMs: performance.now() - start }))
  await new Promise((resolve) => setImmediate(resolve))
  assert.equal(own(session.deriveMessages(), 'invalidated').length, 0)
  await p.step()
  assert.equal(own(p.requests.at(-1), 'invalidated').length, 1)
})

for (const compact of [false, true]) {
  test(
    compact
      ? 'compacted advice gets one notice, never a summary rewrite'
      : 'replace just the owned surface node, preserve log and unrelated text',
    async (t) => {
      const c = config(t)
      let scenario = 'apply',
        count = 0
      const p = await probe(t, c, async (config, req, signal, _, history) => {
        if (scenario === 'error') throw Error('unavailable')
        if (scenario === 'invalid') history.invalidated = ['d71']
        if (scenario === 'apply') return fake('apply')(config, req, signal)
        if (scenario === 'timeout') return fake('timeout')(config, req, signal)
        return []
      })
      const advance = async (mode) => {
        scenario = mode
        writeFileSync(
          join(c.home, 'workspace.json'),
          String(++count).repeat(count),
        )
        const start = p.requests.length
        await p.step()
        assert.ok(p.requests.length > start)
        return p.requests.slice(start)
      }
      await p.step('bash')
      const log = p.agent.session
      const prior = own(p.requests.at(-1), 'recall')[0]
      assert.ok(prior)
      const original = (await log.readEvents()).find(
        (e) => e.type === 'user/message' && e.data.id === prior.id,
      )
      const copy = user(prior.content[0].text)
      log.append('user/message', copy, { surfaceOp: 'append' })
      for (const mode of ['dedup', 'empty', 'timeout', 'error']) {
        for (const full of await advance(mode)) {
          assert.equal(own(full, 'recall').length, 1)
          assert.equal(own(full, 'invalidated').length, 0)
        }
      }
      const summary = user('compressed history from a different owner')
      if (compact) {
        log.append('user/message', summary, {
          surfaceOp: {
            op: 'replace',
            startSeq: original.seq,
            endSeq: original.seq,
          },
          sourceEventSeqs: [original.seq],
        })
      }
      const generation = log.surface.replaceGeneration
      const start = performance.now()
      for (const full of await advance('invalid')) {
        assert.equal(own(full, 'recall').length, 0)
        assert.equal(own(full, 'invalidated').length, 1)
        assert.ok(
          full.some(
            (m) =>
              m.id === copy.id && m.content[0].text === prior.content[0].text,
          ),
        )
        if (compact)
          assert.ok(
            full.some(
              (m) =>
                m.id === summary.id &&
                m.content[0].text === summary.content[0].text,
            ),
          )
      }
      t.diagnostic(
        JSON.stringify({ compact, stepMs: performance.now() - start }),
      )
      for (const full of await advance('invalid'))
        assert.equal(own(full, 'invalidated').length, 1)
      assert.equal(
        log.surface.replaceGeneration,
        generation + (compact ? 0 : 1),
      )
      const events = await log.readEvents()
      assert.deepEqual(
        events.find((e) => e.seq === original.seq),
        original,
      )
      const notices = events.filter(
        (e) =>
          e.type === 'user/message' && e.data.source.form === 'invalidated',
      )
      assert.equal(notices.length, 1)
      assert.deepEqual(notices[0].sourceEventSeqs, [original.seq])
      assert.equal(notices[0].surfaceOp === 'append', compact)
      assert.match(notices[0].data.content[0].text, /已失效/)
    },
  )
}
