// A completed scan and a clean scan are different outcomes. Scanner errors
// stop CI. Recorded advisories block the stable gate, including offline runs.
import { strict as assert } from 'node:assert'
import { spawnSync } from 'node:child_process'
import { appendFileSync, existsSync, mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { programs } from './image-index.mjs'

export const targets = {
  'private-dashboard': ['build/dashboard/observer-server'],
  'linux-full': [
    ...['tailscale', 'tailscaled', 'observer-agent-full', 'observer-migrate', 'tailnet-observer']
      .map(name => 'build/full-check/bin/' + name),
    ...['amd64', 'arm64'].flatMap(arch => ['observer-server', 'observer-lite.exe']
      .map(name => 'build/runtime-check-' + arch + '/' + name)),
    ...['amd64', 'arm64'].flatMap(arch => programs
      .map(name => 'build/image-input/' + arch + '/' + name)),
  ],
  embedded: ['windows-amd64.exe', 'linux-amd64', 'linux-arm64']
    .map(arch => 'build/embedded-ci/mihomo-observer-' + arch),
  'windows-full': [
    ...['x64', 'arm64'].flatMap(arch =>
      ['tailscaled', 'tailscale', 'observer-agent-full', 'observer-doctor', 'Observer-Desktop']
        .map(name => 'build/win-full-' + arch + '/' + name + '.exe')),
    'build/win-preview-x64/Observer-Preview-x64.exe',
    'build/recovery-review.exe',
    'build/android-full-ci/work/libobserver.so',
  ],
  'supply-chain': [], // The root module and both npm dependency trees.
}

function run(file, args, options = {}) {
  const result = spawnSync(file, args, {
    encoding: 'utf8', timeout: 600_000, maxBuffer: 32 << 20, windowsHide: true, ...options,
  })
  if (result.error || result.signal || result.status === null) throw Error('Scanner could not finish: ' + file)
  return result
}

export function advisoryIDs({ status, stdout }) {
  const ids = [...stdout.matchAll(/^Vulnerability #\d+: (GO-\d{4}-\d+)\b/gm)].map(m => m[1])
  if (status === 0 && !ids.length && /No vulnerabilities found\./.test(stdout)) return []
  if (status !== 3 || !ids.length) throw Error('Incomplete govulncheck result (exit ' + status + ')')
  return ids
}

export function npmFindings({ status, stdout }) {
  const report = JSON.parse(stdout)
  const counts = report.metadata?.vulnerabilities
  assert.ok(report.auditReportVersion === 2 && !report.error && counts, 'Invalid npm audit result')
  const fields = ['info', 'low', 'moderate', 'high', 'critical']
  assert.ok(fields.every(k => Number.isSafeInteger(counts[k]) && counts[k] >= 0), 'Incomplete npm audit counts')
  const total = fields.reduce((sum, k) => sum + counts[k], 0)
  assert.ok(total === counts.total && status === (total ? 1 : 0), 'Unexpected npm audit exit code or total')
  return total
}

export function scan(group, scanner, db = '') {
  assert.ok(Object.hasOwn(targets, group), 'Unknown scan group')
  const ids = new Set()
  let npm = 0
  const files = targets[group]
  const options = db ? ['-db', db] : []
  function checkGo(label, args) {
    const result = run(scanner, [...options, ...args])
    const detected = advisoryIDs(result)
    for (const id of detected) ids.add(id)
    console.log(label, detected.length ? detected.join(', ') : 'clean')
  }
  if (group === 'supply-chain') {
    checkGo('root Go module', ['./...'])
    for (const cwd of ['web', 'desktop/frontend']) {
      const result = run('npm', ['audit', '--package-lock-only', '--ignore-scripts', '--audit-level=info',
        '--registry=https://registry.npmjs.org/', '--json'], { cwd })
      const count = npmFindings(result)
      console.log(cwd, 'npm audit findings', count)
      npm += count
    }
  } else {
    for (const file of files) {
      assert.ok(existsSync(file), 'Missing required binary: ' + file)
      checkGo(file, ['-mode=binary', file])
    }
  }
  return ids.size + npm
}

if (import.meta.main) {
  const { GITHUB_OUTPUT, RUNNER_TEMP } = process.env
  const bin = join(RUNNER_TEMP, 'observer-scan')
  mkdirSync(bin, { recursive: true })
  const install = run('go', ['install', 'golang.org/x/vuln/cmd/govulncheck@v1.11.0'], {
    env: { ...process.env, GOBIN: bin, GOTOOLCHAIN: 'local' }, stdio: 'inherit',
  })
  assert.equal(install.status, 0, 'Unable to install pinned govulncheck')
  const count = scan(process.argv[2], join(bin, process.platform === 'win32' ? 'govulncheck.exe' : 'govulncheck'))
  if (count) console.log('::warning::Security findings require review. Stable preflight is blocked.')
  appendFileSync(GITHUB_OUTPUT, 'findings=' + count + '\n')
}
