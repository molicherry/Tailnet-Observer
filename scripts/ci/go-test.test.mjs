import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { coverageSummary } from './coverage.mjs'
import { suites, verifyTests } from './go-test.mjs'

test('report statement-weighted coverage with the package guides, without credit for unmeasured code', () => {
  const module = 'example.invalid/project'
  const lines = ['mode: set', ...['pkg/protocol', 'internal/diagnostics', 'pkg/sdk', 'internal/server', 'internal/storage']
    .flatMap(pkg => [module + '/' + pkg + '/one.go:1.1,2.1 3 1', module + '/' + pkg + '/two.go:3.1,4.1 1 0'])]
  const summary = coverageSummary(lines.join('\r\n') + '\r\n', module)
  assert.match(summary, /coverage · 75\.0%/)
  assert.match(summary, /pkg\/protocol \| 75\.0% \| 80% \| Below guide/)
  assert.match(summary, /internal\/storage \| 75\.0% \| 70% \| Meets guide/)
  assert.match(summary, /internal\/manager \| — \| 80% \| No measured statements/)
  assert.throws(() => coverageSummary(lines.slice(0, -2).join('\n'), module), /Missing profile/)
  assert.throws(() => coverageSummary(lines.join('\n') + '\ninvalid', module))
  assert.throws(() => coverageSummary('mode: set\n', module))
})

test('each targeted job must actually run its named Go tests, without skipped or partial results', () => {
  const workflow = readFileSync(new URL('../../.github/workflows/ci.yml', import.meta.url), 'utf8')
  const used = [...workflow.matchAll(/scripts\/ci\/go-test\.mjs ([a-z]+) /g)].map(m => m[1])
  assert.deepEqual(used.sort(), Object.keys(suites).sort())
  const event = (Test, Action = 'pass') => JSON.stringify({ Package: 'fixture', Test, Action }) + '\n'
  for (const [suite, names] of Object.entries(suites)) {
    const events = names.map(n => event('Test' + n)).join('')
    const pkg = event(undefined)
    assert.equal(verifyTests(suite, events + pkg), names.length)
    for (const invalid of [
      pkg, events, events + event('TestOther', 'fail') + pkg, events.repeat(2) + pkg,
      events.replace('"pass"', '"skip"') + pkg, events + 'invalid\n' + pkg,
    ]) assert.throws(() => verifyTests(suite, invalid))
  }
})
