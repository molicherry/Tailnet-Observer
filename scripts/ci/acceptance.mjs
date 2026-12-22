// Only the explicitly required outcomes enter the receipt. Never copy the
// entire workflow context, job outputs, raw logs or tokens to an artifact.
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { strict as assert } from 'node:assert'
import { targets } from './scan.mjs'

export const jobs = [
  'go-scaffold', 'private-dashboard', 'linux-full', 'embedded',
  'windows-full', 'docs-check', 'supply-chain',
]
export const ids = Array.from({ length: 35 }, (_, i) => 'AT' + String(i + 1).padStart(2, '0'))
export const p0 = ids.filter(id => id !== 'AT19') // AT34 still has a mandatory P0 part.

export function checkMatrix(prd, tests) {
  const rows = [...prd.matchAll(/^\| (AT\d+) \| /gm)].map(m => m[1])
  const matrix = [...tests.matchAll(/^\| \x60(AT\d+)\x60 \| ([^|]+) \| /gm)]
  assert.deepEqual(rows, ids, 'PRD acceptance IDs changed')
  assert.deepEqual(matrix.map(m => m[1]), ids, 'Test matrix must cover AT01–AT35 exactly once')
  for (const [, id, priority] of matrix) {
    const expected = id === 'AT19' ? 'P1' : id === 'AT34' ? 'P0 / P1' : 'P0'
    assert.equal(priority, expected, 'Review changed priority for ' + id)
  }
}

export function receipt(context, needs) {
  const { repository, commit, ref, event, run, attempt } = context
  assert.match(repository, /^[a-zA-Z0-9_.-]+\/[a-zA-Z0-9_.-]+$/)
  assert.match(commit, /^[0-9a-f]{40}$/)
  assert.ok(['push', 'pull_request', 'workflow_dispatch'].includes(event), 'Unknown CI trigger')
  if (event === 'push') assert.equal(ref, 'refs/heads/main')
  if (event === 'pull_request') assert.match(ref, /^refs\/pull\/[1-9]\d*\/merge$/)
  if (event === 'workflow_dispatch') assert.match(ref, /^refs\/(heads|tags)\/.+$/)
  for (const n of [run, attempt]) assert.ok(Number.isSafeInteger(n) && n > 0, 'Invalid run identity')
  assert.deepEqual(Object.keys(needs).sort(), [...jobs].sort(), 'Incomplete or changed job set')
  for (const name of jobs) assert.equal(needs[name]?.result, 'success', 'Required CI job not successful: ' + name)
  const findings = {}
  for (const name of Object.keys(targets)) {
    const value = needs[name].outputs?.findings
    assert.ok(typeof value === 'string' && /^(0|[1-9]\d{0,8})$/.test(value), 'Missing security result: ' + name)
    findings[name] = Number(value)
  }
  return {
    schema: 'observer-ci-v1', repository, commit, event, ref, run, attempt,
    passed: jobs, findings, acceptanceMatrix: ids, fieldAcceptance: 'separate', publishes: false,
  }
}

// Rebuild the allowlisted report from the independently selected run. This
// rejects a PR receipt, a stale attempt, omissions and extra injected fields.
export function verifyReceipt(bytes, context) {
  assert.ok(bytes.length > 0 && bytes.length <= 65536, 'Invalid CI receipt size')
  const data = JSON.parse(bytes.toString('utf8'))
  const expected = receipt({ ...context, event: 'push', ref: 'refs/heads/main' },
    Object.fromEntries(jobs.map(name => [name, {
      result: 'success', outputs: { findings: String(data.findings?.[name]) },
    }])))
  assert.ok(Buffer.from(JSON.stringify(expected, null, 2) + '\n').equals(bytes), 'Incorrect main CI receipt')
  return expected
}

if (import.meta.main) {
  const env = process.env
  const needs = JSON.parse(env.CI_NEEDS)
  const summary = ['## Automated checks', '', '| Required job | Result |', '| --- | --- |']
  for (const name of jobs) {
    const status = needs[name]?.result
    summary.push('| ' + name + ' | ' +
      (['success', 'failure', 'cancelled', 'skipped'].includes(status) ? status : 'missing') + ' |')
  }
  summary.push('', 'Field tests and release approval require separate evidence.', '')
  if (env.GITHUB_STEP_SUMMARY) appendFileSync(env.GITHUB_STEP_SUMMARY, summary.join('\n'))
  checkMatrix(readFileSync('PRD.md', 'utf8'), readFileSync('docs/TESTING.md', 'utf8'))
  const report = receipt({
    repository: env.GITHUB_REPOSITORY, commit: env.GITHUB_SHA,
    event: env.GITHUB_EVENT_NAME, ref: env.GITHUB_REF, run: Number(env.GITHUB_RUN_ID),
    attempt: Number(env.GITHUB_RUN_ATTEMPT),
  }, needs)
  if (env.GITHUB_STEP_SUMMARY) {
    const rows = Object.entries(report.findings).map(([name, count]) => '| ' + name + ' | ' + count + ' |')
    const status = Object.values(report.findings).some(Boolean)
      ? '**Stable preflight blocked by security findings.**' : 'No scan findings. Field evidence still required.'
    appendFileSync(env.GITHUB_STEP_SUMMARY,
      ['\n| Security scan | Findings |', '| --- | ---: |', ...rows, '', status, ''].join('\n'))
  }
  const out = process.argv[2]
  mkdirSync(out, { recursive: true })
  writeFileSync(join(out, 'acceptance.json'), JSON.stringify(report, null, 2) + '\n', { flag: 'wx' })
  console.log('Verified all required jobs and the AT01–AT35 matrix. No field results inferred.')
}
