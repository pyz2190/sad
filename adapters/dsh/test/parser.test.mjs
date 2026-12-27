import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { parseTestFailure } from '../dist/parser.js'
import { relevant, validate } from '../dist/bridge.js'

test('parseTestFailure extracts pytest/unittest/go_test facts and rejects external paths', () => {
  const dir = mkdtempSync(join(tmpdir(), 'dc-parser-'))
  const root = join(dir, 'repo')
  const home = join(dir, 'home')
  const cli = join(dir, 'cli.exe')
  mkdirSync(join(root, 'src', 'parser'), { recursive: true })
  mkdirSync(join(root, 'tests'), { recursive: true })
  mkdirSync(home, { recursive: true })
  writeFileSync(cli, 'stub')
  writeFileSync(join(root, 'src', 'parser', 'lexer.py'), 'def lex(): pass\n')
  writeFileSync(
    join(root, 'tests', 'test_lexer.py'),
    'def test_empty(): pass\n',
  )
  writeFileSync(join(dir, 'outside.py'), 'secret\n')

  try {
    const qualified = parseTestFailure(
      [
        'Traceback (most recent call last):',
        '  File "src/parser/lexer.py", line 32, in lex',
        'project.parser.errors.OptionError: invalid format',
      ].join('\n'),
      root,
    )
    assert.deepEqual(qualified?.tracebackPaths, ['src/parser/lexer.py'])
    assert.equal(qualified?.framework, 'python')
    assert.equal(qualified?.errorType, 'OptionError')
    assert.equal(qualified?.errorSignature, 'invalid_format')
    assert.equal(
      parseTestFailure('project.parser.OptionError: alone', root),
      undefined,
    )
    const pytestOut = [
      '============================= FAILURES =============================',
      'Traceback (most recent call last):',
      `  File "${join(root, 'tests', 'test_lexer.py')}", line 10, in test_empty`,
      `  File "${join(root, 'src', 'parser', 'lexer.py')}", line 42, in lex`,
      `  File "${join(dir, 'outside.py')}", line 1, in leak`,
      '  File "../outside.py", line 1, in traversal',
      'E   ValueError: empty token stream at 0x7f1234',
      'FAILED tests/test_lexer.py::test_empty - ValueError: empty token stream',
    ].join('\n')

    const parsed = parseTestFailure(pytestOut, root)
    assert.ok(parsed)
    assert.equal(parsed.framework, 'pytest')
    assert.equal(parsed.testNode, 'tests/test_lexer.py::test_empty')
    assert.equal(parsed.errorType, 'ValueError')
    assert.equal(parsed.errorSignature, 'empty_token_stream_at_hex')
    assert.deepEqual(parsed.tracebackPaths, [
      'src/parser/lexer.py',
      'tests/test_lexer.py',
    ])

    // Unrelated normal file read must not trigger.
    assert.equal(
      parseTestFailure('def hello():\n  return 42\n', root),
      undefined,
    )

    // dynamicTestRun config validates without a hardcoded signature and triggers on pytest output.
    const cfg = validate({
      cli,
      root,
      home,
      repo: 'demo/pyrepo',
      stage: 'debug',
      operation: 'pytest',
      test: 'auto',
      dynamicTestRun: true,
      mode: 'suggest',
    })
    assert.equal(relevant(cfg, pytestOut), true)
    assert.equal(relevant(cfg, 'plain stdout ok'), false)

    // Site-packages container traceback path maps safely back to tracked repo source.
    mkdirSync(join(root, 'lib', 'matplotlib'), { recursive: true })
    writeFileSync(
      join(root, 'lib', 'matplotlib', 'figure.py'),
      'class Figure: pass\n',
    )
    const sitePkgOut = [
      'Traceback (most recent call last):',
      '  File "/opt/miniconda3/envs/testbed/lib/python3.9/site-packages/matplotlib/figure.py", line 120, in __getstate__',
      'OverflowError: Python int too large',
    ].join('\n')
    const siteParsed = parseTestFailure(sitePkgOut, root)
    assert.ok(siteParsed)
    assert.equal(siteParsed.errorType, 'OverflowError')
    assert.deepEqual(siteParsed.tracebackPaths, ['lib/matplotlib/figure.py'])

    // Go test output detection.
    const goOut = '--- FAIL: TestTokenize (0.01s)\n    lexer_test.go:12: boom'
    const goParsed = parseTestFailure(goOut, root)
    assert.ok(goParsed)
    assert.equal(goParsed.framework, 'go_test')
    assert.equal(goParsed.testNode, 'TestTokenize')
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})
