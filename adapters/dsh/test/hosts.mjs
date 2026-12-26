// A deterministic HTTP fixture. No inference service, network credentials,
// saved prompts or model-directed commands. Only fixed read operations in
// the disposable fixture are requested, using known CLI tool schemas.
import { createServer } from 'node:http'
import { spawn, execFileSync } from 'node:child_process'
import {
  mkdirSync,
  readFileSync,
  writeFileSync,
  existsSync,
  appendFileSync,
  realpathSync,
} from 'node:fs'
import { join, isAbsolute, dirname } from 'node:path'
import { fileURLToPath } from 'node:url'
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createInterface } from 'node:readline'

// Only the generated one-off hook can be trusted in this disposable profile.
// Discover its exact key and hash from the installed version.
async function trustFixture(
  exe,
  env,
  root,
  profile,
  file,
  command,
  check = false,
) {
  const proc = spawn(exe, ['app-server'], {
    cwd: root,
    env,
    windowsHide: true,
    timeout: 15000,
    stdio: ['pipe', 'pipe', 'ignore'],
  })
  const lines = createInterface({ input: proc.stdout })
  const send = (m) => proc.stdin.write(JSON.stringify(m) + '\n')
  try {
    send({
      id: 1,
      method: 'initialize',
      params: {
        clientInfo: { name: 'dc_fixture', version: '1.0.0' },
        capabilities: { experimentalApi: true },
      },
    })
    for await (const line of lines) {
      const msg = JSON.parse(line)
      if (msg.error) throw Error('hook discovery failed')
      if (msg.id === 1) {
        send({ method: 'initialized' })
        send({ id: 2, method: 'hooks/list', params: { cwds: [root] } })
      }
      if (msg.id === 2) {
        const found = msg.result.data[0].hooks
        assert.equal(found.length, 1)
        const hook = found[0]
        assert.ok(
          realpathSync(hook.sourcePath) === realpathSync(file) &&
            hook.source === 'user',
        )
        assert.equal(hook.command, command)
        assert.equal(hook.eventName, 'postToolUse')
        assert.equal(hook.matcher, 'Bash')
        assert.equal(hook.enabled, true)
        if (check) {
          assert.equal(hook.trustStatus, 'trusted')
          return
        }
        assert.match(hook.currentHash, /^sha256:[a-f0-9]{64}$/)
        appendFileSync(
          join(profile, 'config.toml'),
          '\n[hooks.state.' +
            JSON.stringify(hook.key) +
            ']\ntrusted_hash="' +
            hook.currentHash +
            '"\n',
        )
        return
      }
    }
    throw Error('no hook list')
  } finally {
    lines.close()
    proc.stdin.end()
    if (proc.exitCode === null && proc.signalCode === null) {
      const closed = once(proc, 'close')
      proc.kill()
      await closed
    }
  }
}

const path = (p) =>
  fileURLToPath(new URL(p, import.meta.url)).replaceAll('\\', '/')
const read = (p) => JSON.parse(readFileSync(p, 'utf8'))
const safe = (s) => {
  if (!isAbsolute(s) || /["'\r\n$%&|<>!]/.test(s)) throw Error('unsafe path')
  return '"' + s.replaceAll('\\', '/') + '"'
}
function frame(res, type, body) {
  res.write(
    'event: ' + type + '\ndata: ' + JSON.stringify({ type, ...body }) + '\n\n',
  )
}
function anthropic(res, done) {
  const call = {
    type: 'tool_use',
    id: 'toolu_fixture',
    name: 'Bash',
    input: {},
  }
  const message = {
    id: 'msg_fixture',
    type: 'message',
    role: 'assistant',
    model: 'claude-sonnet-4-6',
    content: [],
    stop_reason: null,
    stop_sequence: null,
    usage: { input_tokens: 10, output_tokens: 1 },
  }
  frame(res, 'message_start', { message })
  frame(res, 'content_block_start', {
    index: 0,
    content_block: done ? { type: 'text', text: '' } : call,
  })
  frame(res, 'content_block_delta', {
    index: 0,
    delta: done
      ? { type: 'text_delta', text: 'ok' }
      : {
          type: 'input_json_delta',
          partial_json: JSON.stringify({
            command: 'cat CHECKOUT_LOCK_CONTENTION',
          }),
        },
  })
  frame(res, 'content_block_stop', { index: 0 })
  frame(res, 'message_delta', {
    delta: { stop_reason: done ? 'end_turn' : 'tool_use', stop_sequence: null },
    usage: { output_tokens: 10 },
  })
  frame(res, 'message_stop', {})
}
function responses(res, done, tools, step) {
  const id = 'resp_' + step
  const tool =
    tools.find((t) => t.name === 'exec_command') ??
    tools.find((t) => t.name === 'shell_command') ??
    tools.find((t) => t.name === 'shell')
  const cmd =
    step === 1
      ? 'Get-Content -LiteralPath CHECKOUT_LOCK_CONTENTION'
      : 'Get-Content -LiteralPath ci-fixture.txt'
  const item =
    done || !tool
      ? {
          type: 'message',
          id: 'msg_test',
          role: 'assistant',
          status: 'completed',
          content: [{ type: 'output_text', text: 'ok', annotations: [] }],
        }
      : {
          type: 'function_call',
          id: 'fc_test' + step,
          name: tool.name,
          call_id: 'call_fixed' + step,
          status: 'completed',
          arguments: JSON.stringify(
            tool.name === 'exec_command'
              ? { cmd }
              : tool.name === 'shell'
                ? { command: ['powershell.exe', '-NoProfile', '-Command', cmd] }
                : { command: cmd },
          ),
        }
  const response = {
    id,
    object: 'response',
    model: 'gpt-5.4',
    status: 'in_progress',
    output: [],
  }
  frame(res, 'response.created', { sequence_number: 0, response })
  frame(res, 'response.output_item.added', {
    sequence_number: 1,
    output_index: 0,
    item: { ...item, status: 'in_progress' },
  })
  frame(res, 'response.output_item.done', {
    sequence_number: 2,
    output_index: 0,
    item,
  })
  frame(res, 'response.completed', {
    sequence_number: 3,
    response: {
      ...response,
      output: [item],
      status: 'completed',
      usage: { input_tokens: 5, output_tokens: 4, total_tokens: 9 },
    },
  })
}

export async function hosts(t, c, host) {
  assert.ok(['codex', 'claude-code'].includes(host))
  const { root, home } = c
  writeFileSync(
    join(root, 'ci-fixture.txt'),
    'Failure summary: CHECKOUT_LOCK_CONTENTION',
    { flag: 'wx' },
  )
  const exe =
    process.env[
      host === 'codex' ? 'DEVCONTEXT_CODEX_BIN' : 'DEVCONTEXT_CLAUDE_BIN'
    ]
  assert.ok(isAbsolute(exe))
  assert.ok(!existsSync(join(root, c.signature)))
  const profile = join(home, host)
  mkdirSync(profile)
  const api = host === 'codex' ? 'responses' : 'messages'
  const records = []
  const limit = host === 'codex' ? 2 : 1
  const server = createServer(async (req, res) => {
    if (req.method !== 'POST' || !req.url.split('?')[0].endsWith('/' + api)) {
      res.writeHead(404)
      res.end()
      return
    }
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const data = JSON.parse(Buffer.concat(chunks))
    const input = data.input ?? data.messages
    const text = JSON.stringify(input)
    const tools = data.tools ?? []
    const shell = tools.find((t) =>
      ['shell', 'shell_command', 'exec_command', 'Bash'].includes(t.name),
    )
    const main = !!shell
    const done = !main || records.length >= limit
    if (main) {
      const results =
        host === 'codex'
          ? input.filter((x) => x.type === 'function_call_output')
          : input
              .flatMap((x) => (Array.isArray(x.content) ? x.content : []))
              .filter((x) => x.type === 'tool_result')
      const latest = JSON.stringify(results.at(-1) ?? {})
      records.push({
        tool: shell.name,
        hasResult: latest.includes(c.signature),
        visible: text.includes('[DevContext apply · payment.retry@3'),
      })
    }
    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
    })
    if (host === 'codex') responses(res, done, tools, records.length)
    else anthropic(res, done)
    res.end()
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => {
    server.closeAllConnections()
    server.close()
  })
  const url = 'http://127.0.0.1:' + server.address().port
  const env = {
    PATH: process.env.PATH,
    SystemRoot: process.env.SystemRoot,
    ComSpec: process.env.ComSpec,
    PATHEXT: process.env.PATHEXT,
    HOME: profile,
    USERPROFILE: profile,
    TEMP: profile,
    TMP: profile,
    APPDATA: profile,
    LOCALAPPDATA: profile,
    CODEX_HOME: profile,
    CLAUDE_CONFIG_DIR: profile,
    NO_PROXY: '127.0.0.1,localhost',
    HTTPS_PROXY: 'http://127.0.0.1:1',
    HTTP_PROXY: 'http://127.0.0.1:1',
    DISABLE_AUTOUPDATER: '1',
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
    DISABLE_TELEMETRY: '1',
    CLAUDE_CODE_GIT_BASH_PATH: process.env.DEVCONTEXT_GIT_BASH,
    ANTHROPIC_BASE_URL: url,
    ANTHROPIC_API_KEY: 'local-test-only',
    OPENAI_BASE_URL: url + '/v1',
    CI: '1',
  }
  const hooks = read(path('../../' + host + '/hooks.example.json'))
  const definition = Object.values(hooks.hooks)[0][0].hooks[0]
  const event = host === 'codex' ? 'PostToolUse' : 'PostToolUseFailure'
  assert.deepEqual(hooks, {
    hooks: {
      [event]: [
        {
          matcher: 'Bash',
          hooks: [{ type: 'command', command: definition.command }],
        },
      ],
    },
  })
  definition.command = [
    process.execPath,
    path('../../' + host + '/hook.mjs'),
    join(home, 'adapter.json'),
  ]
    .map(safe)
    .join(' ')
  if (host === 'codex' && process.platform === 'win32') {
    const args = [
      path('../../codex/hook.mjs'),
      join(home, 'adapter.json').replaceAll('\\', '/'),
    ]
    for (const a of args) assert.match(a, /^[a-zA-Z]:\/[a-zA-Z0-9._/-]+$/)
    assert.ok(!existsSync(join(root, 'node.exe')))
    env.PATH = dirname(process.execPath) + ';' + env.PATH
    definition.command = ['node.exe', ...args].join(' ')
  }
  const file = join(profile, host === 'codex' ? 'hooks.json' : 'settings.json')
  writeFileSync(file, JSON.stringify(hooks))
  const args =
    host === 'codex'
      ? [
          'exec',
          '--ephemeral',
          '--sandbox',
          'read-only',
          '--json',
          'offline fixture',
        ]
      : [
          '-p',
          '--model',
          'claude-sonnet-4-6',
          '--no-session-persistence',
          '--strict-mcp-config',
          '--setting-sources',
          'user',
          '--tools',
          'Bash',
          '--allowedTools',
          'Bash(cat CHECKOUT_LOCK_CONTENTION)',
          '--',
          'offline fixture',
        ]
  if (host === 'codex') {
    writeFileSync(
      join(profile, 'config.toml'),
      [
        'model = "gpt-5.4"',
        'model_provider = "fixture"',
        'approval_policy = "never"',
        '[model_providers.fixture]',
        'name="fixture"',
        'base_url="' + url + '/v1"',
        'wire_api="responses"',
        '[features]',
        'hooks=true',
        '[projects.' + JSON.stringify(root) + ']',
        'trust_level="trusted"',
      ].join('\n'),
    )
  }
  const options = {
    cwd: root,
    env,
    windowsHide: true,
    timeout: 35000,
    stdio: ['ignore', 'pipe', 'pipe'],
  }
  const version = execFileSync(exe, ['--version'], options).toString().trim()
  assert.equal(
    version,
    host === 'codex' ? 'codex-cli 0.135.0' : '2.1.205 (Claude Code)',
  )
  if (host === 'codex')
    await trustFixture(exe, env, root, profile, file, definition.command)
  if (host === 'codex')
    await trustFixture(exe, env, root, profile, file, definition.command, true)
  const child = spawn(exe, args, options)
  child.stdout.resume()
  child.stderr.resume()
  const [code] = await once(child, 'close')
  t.diagnostic(JSON.stringify({ host, version, records, code }))
  assert.equal(code, 0)
  assert.equal(records[0].visible, false)
  assert.equal(records.length, limit + 1)
  assert.ok(records.at(-1).hasResult && records.at(-1).visible)
}
