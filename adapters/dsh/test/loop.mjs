import { Context } from '@deepseek-ai/cordis'
import {
  mountAgentLoopTestDependencies,
  mountAgentLoopTestHarness,
} from '@deepseek-ai/dsh-agent-loop-testkit'
import { createUserMessage, LlmAdapter } from '@deepseek-ai/dsh-llm'

import { register } from '../dist/index.js'
import { invoke } from '../dist/bridge.js'

export async function probe(t, c, run = invoke) {
  const ctx = new Context()
  t.after(() => ctx.fiber.dispose())
  await mountAgentLoopTestDependencies(ctx)
  const requests = [],
    errors = [],
    calls = []

  class Capture extends LlmAdapter {
    async *stream(options) {
      requests.push(options.messages)
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text: 'ok' }
      yield { type: 'block-end', index: 0, block: { type: 'text', text: 'ok' } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
  ctx.llm.registerAdapter(['test'], new Capture())

  const tool = {
    description: 'offline failure',
    parameters: { type: 'object', properties: {} },
    output: { schema: { type: 'string' }, render: () => [] },
    execute: async () => {
      throw Error(c.signature)
    },
  }
  for (const name of ['bash', 'read']) ctx.tools.register({ ...tool, name })
  ctx.on('tools/result', (e, r) => {
    if (r.isError) errors.push([e.name, r.error.message])
  })
  await ctx.plugin({
    name: 'devcontext-probe',
    apply(context) {
      register(context, c, async (config, req, signal, args, history) => {
        const start = performance.now()
        const items = await run(config, req, signal, args, history)
        calls.push({
          epoch: req.epoch,
          invalidated: history?.invalidated?.length ?? 0,
          actions: items.map((i) => i.action),
          ms: Math.round(performance.now() - start),
        })
        return items
      })
    },
  })
  const harness = await mountAgentLoopTestHarness(ctx)
  const agent = await harness.create('probe-agent', {
    provider: 'test',
    model: 'capture',
  })
  const visible = () =>
    new Map(
      requests
        .flat()
        .filter(
          (m) => m.source.kind === 'devcontext' && m.source.form === 'recall',
        )
        .map((m) => [m.id, m.content[0].text]),
    )
  let id = 0
  async function step(tool) {
    const before = visible()
    if (tool)
      await ctx.tools.execute({
        agent,
        calls: [
          { type: 'tool-call', id: 'call' + ++id, name: tool, arguments: '{}' },
        ],
        signal: new AbortController().signal,
      })
    agent.followup(
      createUserMessage({
        source: { kind: 'user' },
        content: [{ type: 'text', text: 'continue' }],
      }),
    )
    await agent.whenIdle()
    return [...visible()]
      .filter(([key]) => !before.has(key))
      .map(([, text]) => text)
  }
  return { step, calls, errors, requests, agent }
}
