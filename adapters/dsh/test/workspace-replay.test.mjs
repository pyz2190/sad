import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import {
  existsSync,
  mkdtempSync,
  mkdirSync,
  renameSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Context } from '@deepseek-ai/cordis'
import {
  mountAgentLoopTestDependencies,
  mountAgentLoopTestHarness,
} from '@deepseek-ai/dsh-agent-loop-testkit'
import { createUserMessage, LlmAdapter } from '@deepseek-ai/dsh-llm'
import { register } from '../dist/index.js'
import { invokeDetailed } from '../dist/bridge.js'

test(
  'workspace edit-trigger: single apply, zero duplicate on read, error-safe, immediate DC-02 revoke on clean restore, <300ms total',
  {
    skip:
      !process.env.DEVCONTEXT_TEST_CLI &&
      'set DEVCONTEXT_TEST_CLI to the built executable',
  },
  async (t) => {
    const cli = process.env.DEVCONTEXT_TEST_CLI
    const dir = mkdtempSync(join(tmpdir(), 'dc-ws-replay-'))
    t.after(() => rmSync(dir, { recursive: true, force: true }))

    const root = join(dir, 'repo')
    const home = join(dir, 'home')
    mkdirSync(join(root, 'lib', 'pkg'), { recursive: true })
    mkdirSync(join(root, '.devcontext'), { recursive: true })
    mkdirSync(home, { recursive: true })

    writeFileSync(join(root, 'lib', 'pkg', 'core.py'), 'x = 0\n')
    writeFileSync(join(root, 'lib', 'pkg', 'other.py'), 'y = 0\n')
    writeFileSync(join(root, 'evidence.md'), 'historical boundary note\n')
    writeFileSync(
      join(root, '.devcontext', 'rules.json'),
      JSON.stringify(
        {
          v: 1,
          rules: [
            {
              id: 'auto.demo_review-1',
              owner: 'auto-kb',
              project: 'demo/review',
              kind: 'diagnostic_hint',
              risk: 'low',
              revision: 1,
              expires_at: '2030-01-01T00:00:00Z',
              include_all: [
                {
                  field: 'changed_paths',
                  op: 'in',
                  values: ['lib/pkg/core.py'],
                },
              ],
              include_any: [],
              exclude_any: [],
              no_exclusions_confirmed: true,
              evidence: ['evidence.md'],
              watch_paths: ['lib/pkg/core.py'],
              suite: 'lib/pkg',
              hint: 'Verify config boundary invariants in lib/pkg/core.py before finalizing edits.',
            },
          ],
        },
        null,
        2,
      ) + '\n',
    )

    const git = (...args) =>
      execFileSync('git', ['-C', root, ...args], {
        encoding: 'utf8',
        windowsHide: true,
      }).trim()
    git('init', '-b', 'main')
    git('config', 'user.name', 'test')
    git('config', 'user.email', 'test@example.invalid')
    git('add', '.')
    git('commit', '-m', 'base')
    const commit = git('rev-parse', 'HEAD')

    const now = new Date().toISOString()
    writeFileSync(
      join(home, 'trust.json'),
      JSON.stringify({
        v: 1,
        repositories: [
          {
            repo_id: 'demo/review',
            root,
            branch: 'main',
            commit,
            synced_at: now,
          },
        ],
      }),
    )
    writeFileSync(
      join(home, 'context.json'),
      JSON.stringify({
        v: 1,
        mode: 'suggest',
        project_mode: 'suggest',
        collect: true,
        budget: 800,
      }),
    )
    execFileSync(cli, ['sync', '--repo', 'demo/review'], {
      cwd: root,
      env: { ...process.env, DEVCONTEXT_HOME: home },
      windowsHide: true,
    })

    const cfg = {
      cli,
      root,
      home,
      repo: 'demo/review',
      stage: 'debug',
      operation: 'test',
      test: 'unit',
      mode: 'suggest',
      attempt: 1,
      receipts: 'live',
      dynamicTestRun: true,
      triggerOnChange: true,
      pythonVersion: '3.11',
      timeoutMs: 280,
    }

    const ctx = new Context()
    t.after(() => ctx.fiber.dispose())
    await mountAgentLoopTestDependencies(ctx)

    const requests = []
    const prepares = []
    let nextObs = { status: 'ok', paths: [] }

    class Capture extends LlmAdapter {
      async *stream(options) {
        requests.push(options.messages)
        yield { type: 'block-start', index: 0, blockType: 'text' }
        yield { type: 'text-delta', index: 0, text: 'ok' }
        yield {
          type: 'block-end',
          index: 0,
          block: { type: 'text', text: 'ok' },
        }
        yield { type: 'finish', reason: { kind: 'stop' } }
      }
    }
    ctx.llm.registerAdapter(['test'], new Capture())
    ctx.tools.register({
      name: 'bash',
      description: 'Edit or restore a tracked test file',
      parameters: { type: 'object', properties: {} },
      output: { schema: { type: 'string' }, render: () => [] },
      execute: async () => {
        const other = join(root, 'lib/pkg/other.py')
        if (nextObs.status === 'error') {
          // A deleted tracked path must not be interpreted as clean.
          renameSync(other, other + '.tmp')
        } else {
          if (existsSync(other + '.tmp')) renameSync(other + '.tmp', other)
          for (const [path, base] of [
            ['lib/pkg/core.py', 'x = 0'],
            ['lib/pkg/other.py', 'y = 0'],
          ]) {
            const file = join(root, path)
            const expected =
              base + (nextObs.paths.includes(path) ? ' + 1' : '') + '\n'
            if (readFileSync(file, 'utf8') !== expected)
              writeFileSync(file, expected)
          }
        }
        return 'ok'
      },
    })

    await ctx.plugin({
      name: 'devcontext-ws-replay',
      apply(context) {
        register(context, cfg, async (config, req, signal, args, history) => {
          const out = await invokeDetailed(config, req, signal, args, history)
          const collectMs = history?.collectMs ?? 0
          prepares.push({
            epoch: req.epoch,
            status: out.status,
            exitCode: out.exitCode,
            timedOut: out.timedOut,
            collectMs,
            prepareMs: out.elapsedMs,
            totalMs: collectMs + out.elapsedMs,
            actions: out.items.map((i) => i.action),
            invalidated: history?.invalidated ?? null,
          })
          return out.items
        })
      },
    })

    const harness = await mountAgentLoopTestHarness(ctx)
    const agent = await harness.create('ws-agent', {
      provider: 'test',
      model: 'capture',
    })

    let callSeq = 0
    async function runStep(obs) {
      nextObs = obs
      const t0 = performance.now()
      await ctx.tools.execute({
        agent,
        calls: [
          {
            type: 'tool-call',
            id: 'c' + ++callSeq,
            name: 'bash',
            arguments: '{}',
          },
        ],
        signal: new AbortController().signal,
      })
      agent.followup(
        createUserMessage({
          source: { kind: 'user' },
          content: [{ type: 'text', text: 'step ' + callSeq }],
        }),
      )
      await agent.whenIdle()
      const stepWaitMs = performance.now() - t0
      const latest = requests.at(-1) ?? []
      const dc = latest.filter((m) => m.source.kind === 'devcontext')
      return {
        stepWaitMs,
        recalls: dc.filter((m) => m.source.form === 'recall'),
        invalidated: dc.filter((m) => m.source.form === 'invalidated'),
      }
    }

    // 1. Initial read (clean) -> 0 recalls, 0 prepares
    const s1 = await runStep({ status: 'ok', paths: [] })
    assert.equal(s1.recalls.length, 0)
    assert.equal(prepares.length, 0)

    // 2. Edit core.py -> 1 apply, NO testrun.json fabricated, total wait < 300ms
    const s2 = await runStep({ status: 'ok', paths: ['lib/pkg/core.py'] })
    assert.equal(s2.recalls.length, 1)
    assert.equal(prepares.length, 1)
    assert.equal(existsSync(join(home, 'testrun.json')), false)
    assert.ok(
      prepares[0].totalMs < 300,
      `expected totalMs < 300, got ${prepares[0].totalMs}`,
    )

    // 3. Re-read core.py (unchanged diff) -> still 1 recall, ZERO duplicate injection, ZERO new prepare
    const s3 = await runStep({ status: 'ok', paths: ['lib/pkg/core.py'] })
    assert.equal(s3.recalls.length, 1)
    assert.equal(prepares.length, 1)

    // 4. Git diff collection error -> must NOT falsely invalidate!
    const s4 = await runStep({ status: 'error', paths: [] })
    assert.equal(s4.recalls.length, 1)
    assert.equal(prepares.length, 1)

    // 5. git restore core.py (confirmed clean) -> IMMEDIATE DC-02 invalidation on next request!
    const s5 = await runStep({ status: 'ok', paths: [] })
    assert.equal(s5.recalls.length, 0)
    assert.equal(s5.invalidated.length, 1)
    assert.equal(prepares.length, 2)
    assert.equal(prepares[1].invalidated?.length, 1)
    assert.ok(
      prepares[1].totalMs < 300,
      `expected totalMs < 300, got ${prepares[1].totalMs}`,
    )

    // 6. Re-read core.py while clean -> 0 recalls, 0 new prepares
    const s6 = await runStep({ status: 'ok', paths: [] })
    assert.equal(s6.recalls.length, 0)
    assert.equal(prepares.length, 2)

    // 7. Edit unrelated other.py -> 0 recalls, totalMs < 300
    const s7 = await runStep({ status: 'ok', paths: ['lib/pkg/other.py'] })
    assert.equal(s7.recalls.length, 0)
    assert.equal(prepares.length, 3)
    assert.ok(
      prepares[2].totalMs < 300,
      `expected totalMs < 300, got ${prepares[2].totalMs}`,
    )

    t.diagnostic(
      JSON.stringify({
        prepares,
        stepWaitMs: [s1, s2, s3, s4, s5, s6, s7].map((s) =>
          Number(s.stepWaitMs.toFixed(1)),
        ),
      }),
    )
  },
)
