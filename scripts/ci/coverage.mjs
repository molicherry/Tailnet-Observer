// TESTING §5.3 defines guidance, not a substitute for the acceptance matrix.
import { strict as assert } from 'node:assert'
import { appendFileSync, readFileSync } from 'node:fs'

const thresholds = {
  'pkg/protocol': 80, 'internal/diagnostics': 80, 'internal/manager': 80, 'internal/runner': 80,
  'pkg/sdk': 70, 'internal/server': 70, 'internal/storage': 70,
}

export function coverageSummary(profile, module) {
  const [mode, ...lines] = profile.trimEnd().split(/\r?\n/)
  assert.equal(mode, 'mode: set', 'Expected the root Go set coverage profile')
  const totals = new Map()
  let statements = 0
  let covered = 0
  for (const line of lines) {
    const fields = /^(.+)\/[^/]+\.go:\d+\.\d+,\d+\.\d+ (\d+) ([01])$/.exec(line)
    assert.ok(fields && fields[1].startsWith(module + '/'), 'Unexpected coverage row')
    const name = fields[1].slice(module.length + 1)
    const n = Number(fields[2])
    const count = n * Number(fields[3])
    statements += n
    covered += count
    const totalsForPackage = totals.get(name) ?? { n: 0, count: 0 }
    totalsForPackage.n += n
    totalsForPackage.count += count
    totals.set(name, totalsForPackage)
  }
  assert.ok(Number.isSafeInteger(statements) && statements > 0, 'Empty Go coverage')
  const rows = [
    '## Root Go statement coverage · ' + (100 * covered / statements).toFixed(1) + '%', '',
    '| Package | Observed | Guide | Review |', '| --- | ---: | ---: | --- |',
  ]
  for (const [name, minimum] of Object.entries(thresholds)) {
    const data = totals.get(name)
    if (!data?.n) {
      assert.ok(['internal/manager', 'internal/runner'].includes(name), 'Missing profile for ' + name)
      rows.push('| ' + name + ' | — | ' + minimum + '% | No measured statements |')
      continue
    }
    const percent = 100 * data.count / data.n
    rows.push('| ' + name + ' | ' + percent.toFixed(1) + '% | ' + minimum + '% | ' +
      (percent < minimum ? 'Below guide' : 'Meets guide') + ' |')
  }
  return rows.join('\n') + '\n'
}

if (import.meta.main) {
  const module = readFileSync('go.mod', 'utf8').match(/^module (\S+)/m)[1]
  const summary = coverageSummary(readFileSync(process.argv[2], 'utf8'), module)
  console.log(summary)
  if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, summary)
}
