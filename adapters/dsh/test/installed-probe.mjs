// Test-only DSH profile overlay, never installed in the user's profile.
// No language-model-generated text can invoke a tool in this probe.
import { LlmAdapter, createUserMessage } from '@deepseek-ai/dsh-llm'
import { readFileSync, writeFileSync, appendFileSync } from 'node:fs'
import { join } from 'node:path'
export const name = 'devcontext-installed-probe'
export const inject = ['llm', 'tools']
export function apply(ctx, { home, port }) {
  if (process.env.DEVCONTEXT_TEST_HOME !== home || !Number.isInteger(port))
    throw Error('test environment required')
  const log = (data) =>
    appendFileSync(join(home, 'capture.jsonl'), JSON.stringify(data) + '\n')
  let phase = 0
  const signal = 'CHECKOUT_LOCK_CONTENTION'
  class Local extends LlmAdapter {
    async *stream({ messages }) {
      // Inspect the complete DSH model input, send only synthetic plugin
      // context to a loopback-only classifier. Never copy system or user data.
      const all = messages.filter((m) => m.source.kind === 'devcontext')
      const text = all.map((m) => m.content[0].text).join('\n')
      const result = await fetch(
        'http://127.0.0.1:' + port + '/v1/chat/completions',
        {
          method: 'POST',
          redirect: 'error',
          signal: AbortSignal.timeout(15000),
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            model: 'local',
            temperature: 0,
            max_tokens: 8,
            messages: [
              {
                role: 'user',
                content:
                  'If the following log contains "[DevContext apply", answer apply. If it contains "[DevContext caution", answer caution. Otherwise answer none. Reply with one word.\nLog: ' +
                  text,
              },
            ],
          }),
        },
      )
      if (!result.ok) throw Error('local classifier unavailable')
      const answer = (await result.json()).choices[0].message.content.trim()
      log({
        phase,
        total: messages.length,
        recall: all
          .filter((m) => m.source.form === 'recall')
          .map((m) =>
            m.content[0].text.includes('DevContext apply')
              ? 'apply'
              : 'caution',
          ),
        markers: all.filter((m) => m.source.form === 'invalidated').length,
        answer: /^(apply|caution|none|已失效)$/i.test(answer)
          ? answer
          : 'other',
      })
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text: 'ok' }
      yield { type: 'block-end', index: 0, block: { type: 'text', text: 'ok' } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
  ctx.llm.registerAdapter(['dc-local'], new Local())
  ctx.tools.register({
    name: 'test',
    description: 'Synthetic payment failure',
    parameters: { type: 'object', properties: {} },
    output: { schema: { type: 'string' }, render: () => [] },
    execute: async () => {
      throw Error(signal)
    },
  })
  ctx.on('tools/result', (exec, result) => {
    if (exec.name === 'test')
      log({ failure: result.isError && result.error.message.includes(signal) })
  })
  ctx.on('agent/turn-stopping', async ({ agent, signal }) => {
    if (phase >= 3) return
    phase++
    const path = join(home, 'workspace.json')
    const data = JSON.parse(readFileSync(path, 'utf8'))
    writeFileSync(
      path,
      JSON.stringify({
        ...data,
        sequence: phase,
        runtime_db_engine: ['', '', 'postgres', 'mysql'][phase],
      }),
    )
    if (phase === 1)
      await ctx.tools.execute({
        agent,
        calls: [
          { type: 'tool-call', id: 'fixture', name: 'test', arguments: '{}' },
        ],
        signal,
      })
    agent.inject(
      createUserMessage({
        source: { kind: 'user' },
        content: [{ type: 'text', text: 'continue fixture' }],
      }),
    )
  })
}
