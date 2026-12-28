import test from 'node:test'
import { strict as assert } from 'node:assert'
import { spawnSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { checkMatrix, ids, jobs, p0, receipt, verifyReceipt } from './acceptance.mjs'
import { advisoryIDs, npmFindings, scan, targets } from './scan.mjs'
import { bytes, context, results, scratch } from './fixtures.mjs'

const root = fileURLToPath(new URL('../../', import.meta.url))
const source = file => readFileSync(join(root, file), 'utf8').replaceAll('\r\n', '\n')

test('match the PRD and testing matrix exactly, including the mixed P0/P1 requirement', () => {
  const prd = source('PRD.md')
  const tests = source('docs/TESTING.md')
  checkMatrix(prd, tests)
  assert.equal(ids.length, 35)
  assert.equal(p0.length, 34)
  assert.ok(!p0.includes('AT19') && p0.includes('AT34'))
  assert.throws(() => checkMatrix(prd.replace('| AT02 |', '| AT01 |'), tests))
  assert.throws(() => checkMatrix(prd, tests.replace('| \x60AT35\x60 |', '')))
  assert.throws(() => checkMatrix(prd, tests.replace('| \x60AT34\x60 | P0 / P1 |', '| \x60AT34\x60 | P1 |')))
})

test('all jobs must succeed, with exactly the required set of job IDs', () => {
  for (const job of jobs) {
    for (const state of ['failure', 'skipped', 'cancelled', 'pending', null]) {
      const needs = results()
      needs[job].result = state
      assert.throws(() => receipt(context, needs), /not successful/)
    }
    const incomplete = results()
    delete incomplete[job]
    assert.throws(() => receipt(context, incomplete), /job set/)
  }
  assert.throws(() => receipt(context, { ...results(), extra: { result: 'success' } }), /job set/)
})

test('reject absent, malformed or unbounded scanner outputs', () => {
  for (const job of Object.keys(targets)) {
    for (const bad of [undefined, 0, '00', '', 'NaN', '0.1', '-1', '+1', ' 0', '1000000000', '1\nx']) {
      const needs = results()
      needs[job].outputs.findings = bad
      assert.throws(() => receipt(context, needs), /security result/)
    }
  }
  assert.throws(() => scan('unknown', 'unused'), /Unknown scan group/)
})

test('bind the exact main push and never use a PR or manual run as release evidence', () => {
  const raw = bytes()
  assert.deepEqual(verifyReceipt(raw, context), receipt(context, results()))
  for (const change of [
    { repository: 'other/repo' }, { commit: 'b'.repeat(40) }, { run: 17 }, { attempt: 1 },
  ]) assert.throws(() => verifyReceipt(raw, { ...context, ...change }))
  for (const change of [
    { event: 'pull_request', ref: 'refs/pull/17/merge' },
    { event: 'workflow_dispatch' },
  ]) assert.throws(() => verifyReceipt(bytes({ ...context, ...change }), context))
  for (const change of [
    { event: 'pull_request_target' }, { ref: 'refs/heads/test' }, { run: 0 }, { attempt: -1 },
    { repository: 'not/a/repository' }, { commit: 'deadbeef' },
  ]) assert.throws(() => bytes({ ...context, ...change }))
  for (const body of [
    '', 'not JSON', raw.toString().trim(), ' '.repeat(65537),
    raw.toString().replace('"publishes": false', '"publishes": true'),
    raw.toString().replace('"publishes": false', '"extra": "unexpected", "publishes": false'),
  ]) assert.throws(() => verifyReceipt(Buffer.from(body), context))
})

test('CLI creates only a sanitized result and reports each job even on failures', t => {
  const dir = scratch(t)
  const simulate = (id, needs) => {
    const out = join(dir, id)
    const summary = join(dir, id + '.md')
    const result = spawnSync(process.execPath, ['scripts/ci/acceptance.mjs', out], {
      cwd: root, encoding: 'utf8', windowsHide: true, env: {
        ...process.env, CI_NEEDS: JSON.stringify(needs), GITHUB_REPOSITORY: context.repository,
        GITHUB_SHA: context.commit, GITHUB_REF: context.ref, GITHUB_EVENT_NAME: context.event,
        GITHUB_RUN_ID: String(context.run), GITHUB_RUN_ATTEMPT: String(context.attempt),
        GITHUB_STEP_SUMMARY: summary,
      },
    })
    const text = readFileSync(summary, 'utf8')
    for (const job of jobs) assert.ok(text.includes('| ' + job + ' |'))
    assert.doesNotMatch(text + result.stdout + result.stderr, /unrelated-output/)
    return { status: result.status, text, file: join(out, 'acceptance.json') }
  }
  const needs = results()
  needs['linux-full'].outputs = { findings: '3', extra: 'unrelated-output' }
  const pass = simulate('pass', needs)
  assert.equal(pass.status, 0)
  assert.match(pass.text, /Stable preflight blocked/)
  assert.deepEqual(readFileSync(pass.file), bytes(context, needs))
  assert.doesNotMatch(readFileSync(pass.file, 'utf8'), /unrelated-output/)
  needs.embedded.result = 'skipped'
  const fail = simulate('fail', needs)
  assert.notEqual(fail.status, 0)
  assert.match(fail.text, /embedded \| skipped/)
  assert.equal(existsSync(fail.file), false)
})

test('distinguish completed Go scans from findings, missing tools and incomplete output', () => {
  const output = 'Vulnerability #1: GO-2025-1001\r\n  example\nVulnerability #2: GO-2026-1002\n'
  assert.deepEqual(advisoryIDs({ status: 0, stdout: 'No vulnerabilities found.\n' }), [])
  assert.deepEqual(advisoryIDs({ status: 3, stdout: output }), ['GO-2025-1001', 'GO-2026-1002'])
  for (const [status, stdout] of [[0, ''], [0, output], [2, output], [3, ''], [1, 'No vulnerabilities found.']]) {
    assert.throws(() => advisoryIDs({ status, stdout }))
  }
})

test('npm audit requires a complete report, a consistent total and an appropriate exit code', () => {
  function audit(status, counts = {}, fields = {}) {
    return npmFindings({ status, stdout: JSON.stringify({
      auditReportVersion: 2, metadata: { vulnerabilities: {
        info: 0, low: 0, moderate: 0, high: 0, critical: 0, total: 0, ...counts,
      } }, ...fields,
    }) })
  }
  assert.equal(audit(0), 0)
  assert.equal(audit(1, { low: 1, critical: 2, total: 3 }), 3)
  assert.throws(() => audit(1))
  assert.throws(() => audit(0, { critical: 1, total: 1 }))
  assert.throws(() => audit(1, { high: 1, total: 2 }))
  assert.throws(() => audit(0, { low: -1, critical: 1 }))
  assert.throws(() => audit(0, {}, { error: { code: 'unavailable' } }))
  assert.throws(() => audit(0, {}, { auditReportVersion: 1 }))
  assert.throws(() => npmFindings({ status: 0, stdout: 'invalid' }))
})

test('production and readback use the same Go pin across the Full and receiver kits', () => {
  const version = source('scripts/internal/pinned/official.go').match(/\bOfficialGo\s+=\s+"(go\d+\.\d+\.\d+)"/)?.[1]
  assert.ok(version, 'missing pinned Go release')
  for (const path of ['desktop/go.mod', 'integrations/tsnetserver/go.mod']) {
    assert.equal(source(path).match(/^go (\d+\.\d+\.\d+)$/m)?.[1], version.slice(2), path)
  }
  const checks = [
    ['scripts/build-private-runtime.ps1', `$version -ne '${version}'`],
    ['scripts/test-private-runtime.ps1', `.EndsWith(': ${version}', [StringComparison]::Ordinal)`],
    ['android/build-full.ps1', `(go env GOVERSION) -ne '${version}'`],
    ['scripts/check-windows-migration.ps1', `$ordered.Count) { '${version}' }`],
  ]
  for (const [path, check] of checks) assert.ok(source(path).includes(check), path)
})

test('Linux kit inventories and dependency scans cover the programs in each archive', () => {
  const job = source('.github/workflows/ci.yml').split('\n  linux-full:\n')[1].split(/\n  [\w-]+:\n/)[0]
  const binaries = [...source('scripts/build-linux-full/kit_test.go')
    .matchAll(/"bin\/([^"]+)":\s+0755,/g)].map(([, name]) => name).sort()
  assert.deepEqual(binaries, ['observer-agent-full', 'observer-migrate', 'tailnet-observer', 'tailscale', 'tailscaled'])
  const loops = [...job.matchAll(/^\s+for binary in ([\w. -]+); do$/gm)]
    .map(([, value]) => value.split(' ').sort())
  const runtime = ['observer-lite.exe', 'observer-server']
  assert.deepEqual(loops, [binaries, runtime])
  assert.match(job, /-member "bin\/\$binary" -check/)
  assert.match(job, /file="build\/runtime-check-\$arch\/\$binary"/)
  assert.match(job, /if \[\[ "\$binary" == observer-server \]\]; then flags=\(-web-root web\)/)
  assert.match(job, /phase3-bom -in "\$file" "\$\{flags\[@\]\}" -check "\$report"/)
  const packaged = targets['linux-full'].filter(file => !file.startsWith('build/image-input/'))
  assert.deepEqual(packaged.sort(), [
    ...binaries.map(name => 'build/full-check/bin/' + name),
    ...['amd64', 'arm64'].flatMap(arch => runtime.map(name => 'build/runtime-check-' + arch + '/' + name)),
  ].sort())
})

test('Windows review covers both architectures, preview and unprovisioned recovery', () => {
  const job = source('.github/workflows/ci.yml').split('\n  windows-full:\n')[1].split(/\n  [\w-]+:\n/)[0]
  const binaries = ['tailscaled', 'tailscale', 'observer-agent-full', 'observer-doctor', 'Observer-Desktop']
  assert.deepEqual([...targets['windows-full']].sort(), [
    ...['x64', 'arm64'].flatMap(arch => binaries.map(name => 'build/win-full-' + arch + '/' + name + '.exe')),
    'build/win-preview-x64/Observer-Preview-x64.exe',
    'build/recovery-review.exe',
    'build/android-full-ci/work/libobserver.so',
  ].sort())
  const build = job.split('node scripts/ci/scan.mjs windows-full')[0]
  assert.ok(build.includes('build-windows-setup -preview -out win-preview-x64'))
  const recovery = build.split('\n').find(line => line.includes('-o build/recovery-review.exe'))
  assert.ok(recovery && recovery.includes('ts_omit_logtail,observer_migration') && recovery.endsWith('./cmd/observer-migrate'))
  assert.doesNotMatch(recovery, /-ldflags|trialPublicKey|qualityManifest|recoveryRole/)
})

test('the Windows job checks a keyless standalone Android build and scans its packaged JNI library', () => {
  const job = source('.github/workflows/ci.yml').split('\n  windows-full:\n')[1].split(/\n  [\w-]+:\n/)[0]
  const step = job.split('Build and check standalone Android Full ARM64 without a signer\n')[1].split('\n      - name:')[0]
  assert.ok(step.includes('JAVA_HOME_17_X64') && step.includes("'ndk;28.2.13676358'"))
  assert.match(step, /'n' \| & \$manager .* --install 'ndk;28\.2\.13676358'/)
  assert.doesNotMatch(step, /--licenses|(?:^|\s)yes\s|LocalDevelopmentSigner|\badb\b|upload-artifact|\bsecrets\./m)
  assert.match(step, /\.\/android\/test-full-review\.ps1\n/)
  assert.match(step, /build-full\.ps1 .* -Out android-full-ci -ReviewUnsigned\n/)
  assert.ok(step.includes('Observer-Full-android-arm64-review-unsigned.apk'))
  assert.match(step, /go-test\.mjs android .*androidfullapk.*TestStandaloneReadback.*-android-apk \$apk -apk-sha256 \$digest/)
  assert.ok(job.indexOf(step) > 0 && job.indexOf(step) < job.indexOf('node scripts/ci/scan.mjs windows-full'))
  assert.ok(targets['windows-full'].includes('build/android-full-ci/work/libobserver.so'))
  const script = source('android/build-full.ps1')
  const review = script.split("if ($ReviewUnsigned) {\n    $name = ")[1].split('} elseif ($LocalDevelopmentSigner)')[0]
  assert.ok(script.includes('if ($ReviewUnsigned -and $LocalDevelopmentSigner) { throw'))
  assert.match(review, /Align -c -P 16 4 \$candidate/)
  assert.doesNotMatch(review, /Complete-|local-full-signing|keytool|apksigner/i)
  assert.ok(script.includes('Assert-AndroidFullPayload $apk $work'))
  assert.match(script, /-android-full \$apk -check \$report/)
})

test('main protection gets the same named check on every PR update and push', () => {
  const ci = source('.github/workflows/ci.yml')
  const triggers = ci.split('\non:\n')[1].split('\npermissions:\n')[0]
  for (const event of ['pull_request', 'push']) {
    assert.ok(triggers.includes('  ' + event + ':\n    branches: [main]\n'))
  }
  // Filtering individual updates can leave a required check pending forever.
  assert.doesNotMatch(triggers, /^\s+(?:paths|paths-ignore|branches-ignore|types):/m)
  assert.match(ci, /^  acceptance:\n    name: CI acceptance$/m)
  assert.equal(ci.match(/^    name: CI acceptance$/gm)?.length, 1)
  assert.match(ci, /^permissions:\n  contents: read$/m)
  const merge = { ...context, event: 'pull_request', ref: 'refs/pull/42/merge' }
  assert.equal(receipt(merge, results()).ref, merge.ref)
  for (const ref of ['refs/pull/42/head', 'refs/heads/main', 'refs/tags/v1.0.0']) {
    assert.throws(() => receipt({ ...merge, ref }, results()))
  }
})

test('workflow keeps the same required jobs and explicitly connects every scanner', () => {
  const ci = source('.github/workflows/ci.yml')
  const names = [...ci.split('\njobs:\n')[1].matchAll(/^  ([\w-]+):\n/gm)].map(m => m[1])
  assert.deepEqual(names.sort(), [...jobs, 'acceptance'].sort())
  assert.deepEqual(ci.match(/^    needs: \[([^\]]+)\]$/m)[1].split(', ').sort(), [...jobs].sort())
  assert.match(ci, /^    if: \$\{\{ always\(\) \}\}$/m)
  assert.ok(ci.includes('ci-acceptance-' + '$' + '{{ github.run_id }}-' + '$' + '{{ github.run_attempt }}'))
  for (const group of Object.keys(targets)) {
    const job = ci.split('\n  ' + group + ':\n')[1].split(/\n  [\w-]+:\n/)[0]
    assert.ok(job.includes('node scripts/ci/scan.mjs ' + group + '\n'))
    assert.match(job, /findings: \$\{\{ steps\.security\.outputs\.findings \}\}/)
    assert.match(job, /id: security/)
  }
  assert.doesNotMatch(ci, /continue-on-error:\s*true|pull_request_target|write-all/)
})
