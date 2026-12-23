import test from 'node:test'
import { strict as assert } from 'node:assert'
import { execFileSync } from 'node:child_process'
import { generateKeyPairSync, sign } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { bindRun, plan, preflight, resolveTag } from './release.mjs'
import { candidate, canonical, hash, products, publicationDocs, version } from './manifest.mjs'
import { ids, p0 } from './acceptance.mjs'
import { bytes, context, imageIndex, results, scratch } from './fixtures.mjs'

const beta = 'v0.2.1-beta.7'
const stable = 'v1.0.1'
const date = '2026-03-20'
const heading = tag => '## [' + tag + '] - ' + date + '\n\n- Fixture entry.\n\n'
const notes = '# Changes\n\n## [Unreleased]\n\n' + heading(stable) + heading(beta)

// Use real Git objects, with no remotes, credentials, signing, or user hooks.
// The test repository is separate from the source checkout.
function fixture(t, en = notes, zh = notes) {
  const dir = scratch(t)
  const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => !/^GIT_/i.test(k)))
  const git = (...args) => execFileSync('git', ['-c', 'core.hooksPath=.no-hooks', '-c', 'core.autocrlf=false',
    '-c', 'user.email=fixture@example.invalid', '-c', 'user.name=Fixture',
    '-c', 'commit.gpgsign=false', '-c', 'tag.gpgsign=false', ...args],
  { cwd: dir, env, windowsHide: true, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }).trim()
  git('init', '-q', '-b', 'main', '--template=', '--object-format=sha1')
  mkdirSync(join(dir, 'docs', 'zh-CN'), { recursive: true })
  writeFileSync(join(dir, 'CHANGELOG.md'), en)
  writeFileSync(join(dir, 'docs', 'zh-CN', 'CHANGELOG.md'), zh)
  git('add', '--', 'CHANGELOG.md', 'docs/zh-CN/CHANGELOG.md')
  git('commit', '-q', '-m', 'fixture')
  const head = git('rev-parse', 'HEAD')
  git('update-ref', 'refs/remotes/origin/main', head)
  const check = (event = {}) => resolveTag(dir, { channel: 'stable', tag: stable,
    repository: context.repository, trigger: 'workflow_dispatch', ref: 'refs/heads/main', sha: head, ...event })
  return { dir, git, head, check }
}

test('both annotated tag templates work with the documented Git commands and unprefixed changelog headings', t => {
  const entries = notes.replaceAll('## [v', '## [')
  const { dir, git, head, check } = fixture(t, entries, entries)
  for (const [channel, tag, placeholder] of [['beta', beta, '<vX.Y.Z-beta.N>'], ['stable', stable, '<vX.Y.Z>']]) {
    const body = readFileSync(new URL('../../docs/release/' + channel + '-tag.txt', import.meta.url), 'utf8')
      .replaceAll('\r\n', '\n').replace(placeholder, tag).replaceAll(/<[^<>\n]+>/g, '示例').trim()
    assert.ok(body.startsWith('Tailnet Observer ' + tag + ' · 示例\n\n'))
    const file = join(dir, 'tag notes.txt')
    writeFileSync(file, body + '\n')
    git('tag', '-a', '-F', file, tag, head)
    const ref = 'refs/tags/' + tag
    assert.equal(git('cat-file', '-t', ref), 'tag')
    assert.equal(git('rev-parse', ref + '^{commit}'), head)
    assert.equal(git('tag', '-l', tag, '--format=%(contents)'), body)
    const result = check({ channel, tag, ...(channel === 'beta' ? { trigger: 'push', ref } : {}) })
    assert.equal(result.commit, head)
    assert.equal(result.date, date)
  }
})

test('separate strict stable and beta version syntax', () => {
  assert.deepEqual(version('beta', beta), { beta: true, milestone: true })
  assert.deepEqual(version('stable', stable), { beta: false, milestone: false })
  assert.deepEqual(version('stable', 'v0.3.0'), { beta: false, milestone: true })
  assert.throws(() => version('stable', beta))
  assert.throws(() => version('beta', stable))
  assert.throws(() => version('rc', stable))
  for (const invalid of [
    undefined, '', 'v1', 'v2.3', '1.0.0', 'v01.2.3', 'v0.00.0', 'v2.1.01', 'v1.2.3+build',
    'v1.2.3-beta.0', 'v1.2.3-beta.02', 'v1.2.3-rc.1', 'v1.2.3-beta.4/foo', 'v1.2.3\n',
    'v1.2.3$(echo)', '../v1.2.3', 'v1.2.3-' + 'a'.repeat(70),
  ]) {
    for (const channel of ['stable', 'beta']) assert.throws(() => version(channel, invalid))
  }
})

test('an annotated main tag supports a later evidence commit and both beta triggers', t => {
  const { git, head, check } = fixture(t, notes, notes.replaceAll('[v', '[').replaceAll('\n', '\r\n'))
  for (const tag of [beta, stable]) git('tag', '-a', tag, '-m', 'fixture')
  const object = git('rev-parse', 'refs/tags/' + beta)
  git('commit', '-q', '--allow-empty', '-m', 'separate evidence')
  const sha = git('rev-parse', 'HEAD')
  git('update-ref', 'refs/remotes/origin/main', sha)
  assert.deepEqual(check({ sha }), { channel: 'stable', tag: stable, repository: context.repository,
    commit: head, date, object: git('rev-parse', 'refs/tags/' + stable) })
  const manual = check({ channel: 'beta', tag: beta, sha })
  assert.equal(manual.commit, head)
  for (const revision of [head, object]) {
    assert.deepEqual(check({ channel: 'beta', tag: beta, trigger: 'push',
      ref: 'refs/tags/' + beta, sha: revision }), manual)
  }
  assert.throws(() => check({ channel: 'beta', tag: beta, trigger: 'push',
    ref: 'refs/tags/' + beta, sha }), /triggering/)
  assert.throws(() => check(), /triggering/)
  assert.throws(() => check({ sha, ref: 'refs/heads/feature' }), /triggering/)
  assert.throws(() => check({ trigger: 'push', ref: 'refs/tags/' + stable }), /triggering/)
  git('update-ref', 'refs/remotes/origin/main', head)
  assert.throws(() => check({ sha }), /trusted main/)
})

test('lightweight, renamed and nested tags do not bind the intended release', t => {
  const { git, check } = fixture(t)
  git('tag', stable)
  assert.throws(() => check(), /annotated/)
  git('tag', '-a', beta, '-m', 'fixture')
  git('update-ref', 'refs/tags/' + stable, git('rev-parse', 'refs/tags/' + beta))
  assert.throws(() => check(), /own name/)
  git('tag', '-f', '-a', stable, beta, '-m', 'nested')
  assert.throws(() => check(), /directly/)
})

test('a tag on a merged side branch is not a tested main revision', t => {
  const { git, check } = fixture(t)
  git('switch', '-q', '-c', 'side')
  git('commit', '--allow-empty', '-q', '-m', 'side')
  git('tag', '-a', stable, '-m', 'side')
  git('switch', '-q', 'main')
  git('merge', '-q', '--no-ff', 'side', '-m', 'merge')
  const sha = git('rev-parse', 'HEAD')
  git('update-ref', 'refs/remotes/origin/main', sha)
  assert.throws(() => check({ sha }), /not on main/)
})

test('require two nonempty, unambiguous changelog sections with a matching real date', t => {
  for (const [en, zh, message] of [
    [notes, heading(beta), /Missing/],
    [notes + heading(stable), notes, /duplicate/],
    [notes.replace('- Fixture entry.', ''), notes, /empty/],
    [notes, notes.replace(date, '2026-03-21'), /dates differ/],
    [notes.replace(date, '2026-02-30'), notes, /Invalid changelog/],
  ]) {
    const { git, check } = fixture(t, en, zh)
    git('tag', '-a', stable, '-m', 'fixture')
    assert.throws(() => check(), message)
  }
})

test('only the latest completed main push from the expected workflow can supply a receipt', () => {
  const run = { path: '.github/workflows/ci.yml', head_branch: 'main', head_sha: context.commit,
    event: 'push', repository: { full_name: context.repository }, status: 'completed', conclusion: 'success',
    id: context.run, run_attempt: context.attempt }
  const target = { commit: context.commit, repository: context.repository }
  assert.deepEqual(bindRun(target, run), { ...target, run: context.run, attempt: context.attempt })
  assert.throws(() => bindRun(target, undefined))
  for (const delta of [
    { path: '.github/workflows/release-beta.yml' }, { event: 'pull_request' }, { event: 'workflow_dispatch' },
    { head_branch: 'feature' }, { head_sha: 'b'.repeat(40) }, { status: 'in_progress' },
    { repository: { full_name: 'example/fork' } }, { conclusion: 'skipped' }, { conclusion: 'failure' },
    { id: 0 }, { run_attempt: '2' }, { run_attempt: Number.MAX_SAFE_INTEGER + 1 },
  ]) assert.throws(() => bindRun(target, { ...run, ...delta }))
})

test('beta proposes a pre-release only and lists open checks without conferring release authority', () => {
  const needs = results()
  needs['windows-full'].outputs.findings = '1'
  const target = { ...context, tag: beta, channel: 'beta', date }
  const preview = plan(target, bytes(context, needs))
  assert.deepEqual(preview.release, { name: 'Tailnet Observer ' + beta, tag_name: beta,
    target_commitish: context.commit, prerelease: true, make_latest: 'false' })
  assert.equal(preview.mode, 'ci-only')
  assert.equal(preview.publishes, false)
  assert.equal(preview.signedManifestSHA256, null)
  assert.equal(preview.payloadBytesCheckedInCI, false)
  assert.deepEqual(preview.securityReviewRequired, ['windows-full'])
  assert.deepEqual(preview.pendingP0, p0)
  assert.throws(() => plan({ ...target, attempt: 3 }, bytes()))
  const official = { ...target, tag: stable, channel: 'stable' }
  assert.throws(() => plan(official, bytes(context, needs)), /Security findings/)
  assert.throws(() => plan(official, bytes()), /signed evidence/)
})

test('separate read-only workflows pin actions and never publish or interpolate a tag into the shell', () => {
  const get = path => readFileSync(new URL('../../.github/' + path, import.meta.url), 'utf8').replaceAll('\r\n', '\n')
  const betaCI = get('workflows/release-beta.yml')
  const stableCI = get('workflows/release-stable.yml')
  const action = get('actions/release-preflight/action.yml')
  assert.match(betaCI, /tags: \['v\*\.\*\.\*-beta\.\*'\]/)
  assert.match(betaCI, /github\.event\.created && !github\.event\.deleted/)
  assert.doesNotMatch(stableCI, /\b(?:push|release|pull_request|schedule):/)
  for (const [wf, channel] of [[betaCI, 'beta'], [stableCI, 'stable']]) {
    assert.match(wf, /permissions:\n  actions: read\n  contents: read/)
    assert.match(wf, /workflow_dispatch:/)
    assert.match(wf, /ref: main\n +fetch-depth: 0\n +persist-credentials: false/)
    assert.ok(wf.includes('channel: ' + channel + '\n'))
  }
  assert.match(action, /digest-mismatch: error/)
  assert.match(action, /ci-acceptance-.*outputs\.run.*outputs\.attempt/)
  for (const file of [betaCI, stableCI, action, get('workflows/ci.yml')]) {
    assert.doesNotMatch(file, /: write\b|write-all|secrets\.|gh release|git push|docker push|run: [^\n]*\$\{\{/)
    for (const [, use] of file.matchAll(/uses: ([^\s]+)/g)) {
      assert.match(use, /^(?:actions\/[\w-]+@[0-9a-f]{40}|\.\/\.github\/actions\/release-preflight)$/)
    }
  }
})

test('resolve and plan recheck the exact run after download without contacting GitHub', t => {
  const { dir, git, head } = fixture(t)
  git('tag', '-a', beta, '-m', 'fixture')
  git('tag', '-a', stable, '-m', 'fixture')
  const runner = scratch(t)
  const env = {
    RELEASE_CHANNEL: 'beta', RELEASE_TAG: beta, GITHUB_REPOSITORY: context.repository,
    GITHUB_SHA: head, GITHUB_REF: 'refs/tags/' + beta, GITHUB_EVENT_NAME: 'push',
    RUNNER_TEMP: runner, GITHUB_OUTPUT: join(runner, 'output'), GITHUB_STEP_SUMMARY: join(runner, 'summary'),
  }
  const response = { path: '.github/workflows/ci.yml', head_branch: 'main', head_sha: head,
    event: 'push', repository: { full_name: context.repository }, status: 'completed', conclusion: 'success',
    id: context.run, run_attempt: context.attempt }
  let calls = 0
  const getRuns = query => {
    assert.equal(query, 'repos/' + context.repository +
      '/actions/workflows/ci.yml/runs?branch=main&event=push&per_page=1&head_sha=' + head)
    calls++
    return { workflow_runs: [response] }
  }
  preflight(dir, env, 'resolve', getRuns)
  assert.equal(readFileSync(env.GITHUB_OUTPUT, 'utf8'), 'run=135\nattempt=2\n')
  const verified = join(runner, 'verified-ci')
  const download = join(verified, 'acceptance.json')
  const plans = join(runner, 'release-ci')
  mkdirSync(verified)
  writeFileSync(download, bytes({ ...context, commit: head }))
  response.run_attempt++
  assert.throws(() => preflight(dir, env, 'plan', getRuns), /Incorrect main CI receipt/)
  assert.ok(!existsSync(plans))
  writeFileSync(download, bytes({ ...context, commit: head, attempt: response.run_attempt }))
  assert.throws(() => preflight(dir, { ...env, RELEASE_CHANNEL: 'stable', RELEASE_TAG: stable,
    GITHUB_REF: context.ref, GITHUB_EVENT_NAME: 'workflow_dispatch' }, 'plan', getRuns), /evidence directory/)
  assert.ok(!existsSync(plans))
  preflight(dir, env, 'plan', getRuns)
  assert.equal(calls, 4)
  assert.deepEqual(readdirSync(plans), ['release-plan.json'])
  const report = JSON.parse(readFileSync(join(plans, 'release-plan.json'), 'utf8'))
  assert.equal(report.publishes, false)
  assert.equal(report.tagObject, git('rev-parse', 'refs/tags/' + beta))
  assert.equal(report.release.target_commitish, head)
  assert.equal(report.ci.attempt, 3)
  assert.equal(report.signedInventory, null)
  assert.equal(report.releaseNotesMarkdown, null)
  assert.match(readFileSync(env.GITHUB_STEP_SUMMARY, 'utf8'), /No signed inventory supplied/)
  assert.match(readFileSync(env.GITHUB_STEP_SUMMARY, 'utf8'), /Pre-release/)
})

test('stable workflow resolves a signed archive on a later main commit, without moving the tag', async t => {
  const { dir, git, head } = fixture(t)
  git('tag', '-a', stable, '-m', 'fixture')
  const runner = scratch(t)
  const receipt = join(runner, 'verified-ci', 'acceptance.json')
  const proofs = join(runner, 'evidence.json')
  const payload = join(runner, 'payload')
  const archive = join(dir, 'release-evidence', stable)
  for (const folder of [payload, archive, join(runner, 'verified-ci')]) mkdirSync(folder, { recursive: true })
  const keys = generateKeyPairSync('ed25519')
  const key = keys.publicKey.export({ format: 'pem', type: 'spki' })
  writeFileSync(receipt, bytes({ ...context, commit: head }))
  writeFileSync(proofs, canonical(Object.fromEntries(ids.map(id => [id, hash('synthetic ' + id)]))))
  for (const name of [...publicationDocs, ...products(stable)]) {
    writeFileSync(join(payload, name), name === 'RELEASE_PUBLIC_KEY.pem' ? key
      : name === 'IMAGES.json' ? canonical(imageIndex(stable)) : 'synthetic ' + name)
  }
  await candidate('prepare', payload, archive, receipt, stable, proofs)
  const manifest = join(archive, 'RELEASE_MANIFEST.txt')
  writeFileSync(manifest + '.sig', sign(null, readFileSync(manifest), keys.privateKey))
  git('add', '--', 'release-evidence')
  git('commit', '-q', '-m', 'synthetic metadata only')
  const revision = git('rev-parse', 'HEAD')
  git('update-ref', 'refs/remotes/origin/main', revision)
  const env = {
    RELEASE_CHANNEL: 'stable', RELEASE_TAG: stable, RELEASE_VERIFY_KEY: key,
    GITHUB_REPOSITORY: context.repository, GITHUB_SHA: revision,
    GITHUB_REF: context.ref, GITHUB_EVENT_NAME: 'workflow_dispatch', RUNNER_TEMP: runner,
    GITHUB_OUTPUT: join(runner, 'output'), GITHUB_STEP_SUMMARY: join(runner, 'summary'),
  }
  const getRuns = query => {
    assert.ok(query.endsWith('head_sha=' + head))
    return { workflow_runs: [{ path: '.github/workflows/ci.yml', head_branch: 'main', head_sha: head,
      event: 'push', repository: { full_name: context.repository }, status: 'completed', conclusion: 'success',
      id: context.run, run_attempt: context.attempt }] }
  }
  preflight(dir, env, 'resolve', getRuns)
  assert.throws(() => preflight(dir, { ...env, RELEASE_VERIFY_KEY: '' }, 'plan', getRuns), /verification key/)
  preflight(dir, env, 'plan', getRuns)
  const raw = readFileSync(join(runner, 'release-ci', 'release-plan.json'), 'utf8')
  const report = JSON.parse(raw)
  assert.equal(report.publishes, false)
  assert.equal(report.release.prerelease, false)
  assert.equal(report.release.target_commitish, head)
  assert.notEqual(report.release.target_commitish, revision)
  assert.equal(report.signedManifestSHA256, hash(readFileSync(manifest)))
  assert.equal(report.signedInventory.total, 33)
  assert.match(report.releaseNotesMarkdown, /Observer-Setup-v1\.0\.1-x64\.exe/)
  assert.ok(readFileSync(env.GITHUB_STEP_SUMMARY, 'utf8').includes(report.releaseNotesMarkdown.trim()))
  assert.match(readFileSync(env.GITHUB_STEP_SUMMARY, 'utf8'), /20 product files \(Linux 14, Windows 5, Android 1\)/)
  assert.deepEqual(report.pendingP0, [])
  assert.doesNotMatch(raw, /BEGIN PUBLIC KEY|synthetic/)
})
