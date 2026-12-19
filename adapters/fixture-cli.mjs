// Offline child-process double for adapter tests only. Never use in production.
// Invoke with a fixed Node executable and an explicit argv, without a shell.
import { readFileSync } from 'node:fs'

const scenario = process.argv[2]
const files = new Map([
  ['empty', 'prepare.response.empty.json'],
  ['caution', 'prepare.response.json'],
  ['apply', 'prepare.response.apply.json'],
  ['stale', 'prepare.response.json'],
])

const req = JSON.parse(readFileSync(0, 'utf8'))
if (scenario === 'timeout') {
  setTimeout(() => process.exit(1), 2000)
} else if (scenario === 'invalid') {
  process.stdout.write('not JSON\n')
} else if (files.has(scenario)) {
  const url = new URL('../contracts/v1/' + files.get(scenario), import.meta.url)
  const response = JSON.parse(readFileSync(url, 'utf8'))
  response.request = req.request
  response.epoch = req.epoch
  if (scenario === 'stale') response.request = req.request === 'old' ? 'other' : 'old'
  if (req.mode !== 'suggest') response.items = []
  process.stdout.write(JSON.stringify(response) + '\n')
} else {
  process.stderr.write('expected empty, caution, apply, stale, timeout or invalid\n')
  process.exitCode = 1
}
