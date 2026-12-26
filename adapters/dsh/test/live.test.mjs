import test from 'node:test'
import assert from 'node:assert/strict'
import { cpSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { config, samples } from './support.mjs'
import { probe } from './loop.mjs'
import { installed } from './installed.mjs'

const cli = process.env.DEVCONTEXT_TEST_CLI
test(
  process.env.DEVCONTEXT_TEST_HOST
    ? 'installed host + local protocol fixture'
    : process.env.DEVCONTEXT_DSH_BIN
      ? 'installed DSH + local classifier'
      : 'real checkout Git + SQLite + prepare, DSH and two executable Hook replays',
  { skip: !cli && 'set DEVCONTEXT_TEST_CLI to the built executable' },
  async (t) => {
    const c = { ...config(t), cli }
    const { home, root } = c
    const env = {
      ...process.env,
      DEVCONTEXT_HOME: home,
      DEVCONTEXT_DEMO: '',
      DEVCONTEXT_DEMO_NOW: '',
    }
    const command = (exe, args, input = '') =>
      execFileSync(exe, args, {
        cwd: root,
        env,
        input,
        encoding: 'utf8',
        timeout: 10000,
      }).trim()
    const git = (...args) => command('git', args)
    const put = (name, data) =>
      writeFileSync(join(home, name), JSON.stringify(data))
    cpSync(
      fileURLToPath(
        new URL('../../../testdata/checkout/fixture', import.meta.url),
      ),
      root,
      { recursive: true },
    )
    git('init', '-q', '-b', 'main')
    git('-c', 'core.autocrlf=false', 'add', '.')
    git(
      '-c',
      'user.name=Fixture',
      '-c',
      'user.email=example@example.com',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '-qm',
      'fixture',
    )
    const commit = git('rev-parse', 'HEAD')
    const observed_at = new Date().toISOString()
    put('adapter.json', c)
    put('trust.json', {
      v: 1,
      repositories: [
        {
          repo_id: c.repo,
          root,
          commit,
          branch: 'main',
          synced_at: observed_at,
        },
      ],
    })
    command(cli, ['sync', '--repo', c.repo])
    const { dependency_digest } = JSON.parse(
      command(cli, [
        'digest',
        '--repo',
        c.repo,
        '--rule',
        'payment.retry',
        '--operation',
        c.operation,
        '--test',
        c.test,
      ]),
    )
    // Synthetic authorization belongs exclusively to this disposable checkout.
    const shared = {
      v: 1,
      repo: c.repo,
      operation: c.operation,
      test: c.test,
      observed_at,
      expires_at: new Date(Date.now() + 3600000).toISOString(),
    }
    put('context.json', {
      v: 1,
      mode: 'suggest',
      project_mode: 'suggest',
      collect: true,
    })
    put('ci.json', {
      ...shared,
      sequence: 5,
      failure_revision: commit,
      run: '7',
      job: 'integration-test',
      job_attempt: '2',
      error_code: 'flaky_db_lock',
      stack_tag: 'retry_transaction',
      db_engine: 'postgres',
      failure_ref: c.failureRef,
    })
    put('proof.json', {
      ...shared,
      sequence: 7,
      dependency_digest,
      retry_safe: true,
    })
    const set = (sequence, runtime_db_engine) =>
      put('workspace.json', {
        ...shared,
        path: c.watchPaths[1],
        stage: c.stage,
        sequence,
        runtime_db_engine,
      })
    if (process.env.DEVCONTEXT_DSH_BIN) {
      set(1, '')
      return installed(t, c)
    }
    if (process.env.DEVCONTEXT_TEST_HOST) {
      set(1, 'postgres')
      const { hosts } = await import('./hosts.mjs')
      return hosts(t, c, process.env.DEVCONTEXT_TEST_HOST)
    }
    const dsh = await probe(t, c)
    assert.deepEqual(await dsh.step('read'), [])
    const hook = (host) => {
      const script = fileURLToPath(
        new URL('../../' + host + '/hook.mjs', import.meta.url),
      )
      const e = { ...samples(host)[0], cwd: root }
      const result = JSON.parse(
        command(
          process.execPath,
          [script, join(home, 'adapter.json')],
          JSON.stringify(e),
        ),
      )
      return result.hookSpecificOutput?.additionalContext
    }
    const steps = [
      ['', 'caution'],
      ['postgres', 'apply'],
      ['mysql', undefined],
    ]
    for (const [i, [engine, expected]] of steps.entries()) {
      set(i + 1, engine)
      const start = dsh.requests.length
      const messages = await dsh.step(i === 0 ? 'bash' : undefined)
      const forms = (full) =>
        full
          .filter((m) => m.source.kind === 'devcontext')
          .map((m) => m.source.form)
      if (expected) {
        const first = dsh.requests[start]
        assert.equal(forms(first).filter((f) => f === 'recall').length, 1)
        assert.ok(
          first.some(
            (m) =>
              m.source.kind === 'devcontext' &&
              m.content[0].text.includes('DevContext ' + expected),
          ),
        )
      }
      if (engine === 'mysql') {
        assert.ok(dsh.requests.length > start)
        for (const full of dsh.requests.slice(start))
          assert.deepEqual(forms(full), ['invalidated', 'invalidated'])
      }
      const action = (text) => text?.match(/DevContext (caution|apply)/)?.[1]
      const actual = [
        action(messages[0]),
        action(hook('codex')),
        action(hook('claude-code')),
      ]
      t.diagnostic(
        JSON.stringify({
          engine,
          call: dsh.calls.at(-1),
          dshInput: actual[0] ?? null,
          codex: actual[1] ?? null,
          claude: actual[2] ?? null,
        }),
      )
      assert.deepEqual(actual, [expected, expected, expected])
      assert.equal(messages.length, expected ? 1 : 0)
      assert.deepEqual(await dsh.step('bash'), [])
      assert.equal(dsh.calls.length, i + 1)
    }
    assert.deepEqual(
      dsh.calls.map((c) => c.actions),
      [['caution'], ['apply'], []],
    )
    set(4, 'postgres')
    const { failureRef, ...withoutCI } = c
    put('adapter.json', withoutCI)
    assert.equal(hook('codex'), undefined)
    assert.equal(hook('claude-code'), undefined)
    put('adapter.json', c)
    assert.match((await dsh.step())[0], /DevContext apply/)
    const active = JSON.parse(
      command(cli, ['draft', 'active', '--repo', c.repo]),
    )
    const rule = active.find((r) => r.RuleID === 'payment.retry')
    command(cli, [
      'draft',
      'revoke',
      '--repo',
      c.repo,
      '--id',
      rule.RuleID,
      '--digest',
      rule.RuleDigest,
    ])
    const start = dsh.requests.length
    await dsh.step()
    await dsh.step()
    assert.ok(dsh.requests.length >= start + 2)
    for (const full of dsh.requests.slice(start)) {
      const own = full.filter((m) => m.source.kind === 'devcontext')
      assert.deepEqual(
        own.map((m) => m.source.form),
        ['invalidated', 'invalidated', 'invalidated'],
      )
    }
  },
)
