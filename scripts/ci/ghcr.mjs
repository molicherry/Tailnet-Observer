// This workflow handles development images only. Never execute contents
// of an artifact. Derive every destination from the trusted checkout.
import { strict as assert } from 'node:assert'
import { execFileSync, spawnSync } from 'node:child_process'
import { appendFileSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { verifyReceipt } from './acceptance.mjs'
import { imageLayouts } from './docker.mjs'
import { checkImageIndex, developmentNamespace, roles } from './image-index.mjs'
import { canonical, hash } from './manifest.mjs'
import { trustedRun } from './release.mjs'

const repository = 'molicherry/Tailnet-Observer'
const envNames = {
  'observer-server': 'OBSERVER_SERVER_IMAGE',
  'observer-full-core': 'OBSERVER_FULL_CORE_IMAGE',
  'observer-agent-full': 'OBSERVER_FULL_IMAGE',
  'observer-agent-lite': 'OBSERVER_LITE_IMAGE',
}
const options = { windowsHide: true, stdio: ['ignore', 'pipe', 'pipe'], maxBuffer: 4 << 20, timeout: 60_000 }

export function target(env, local, upstream) {
  assert.equal(env.GITHUB_REPOSITORY, repository)
  assert.equal(env.GITHUB_EVENT_NAME, 'workflow_dispatch')
  assert.equal(env.GITHUB_REF, 'refs/heads/main')
  assert.equal(env.GITHUB_REF_PROTECTED, 'true')
  assert.match(local, /^[a-f0-9]{40}$/)
  assert.notEqual(local, '0'.repeat(40))
  assert.equal(local, env.GITHUB_SHA)
  assert.equal(upstream, local)
  return { repository, commit: local }
}

export function plan(index, commit, expected) {
  assert.match(commit, /^[a-f0-9]{40}$/)
  const tag = 'sha-' + commit
  checkImageIndex(index, tag, false)
  assert.equal(index.namespace, developmentNamespace)
  assert.equal(hash(canonical(index)), expected)
  assert.deepEqual(index.images.map(i => i.name), Object.keys(roles))
  return index.images.map(i => {
    const path = developmentNamespace + '/' + i.name
    return { name: i.name, digest: i.digest, ref: path + ':' + tag, pinned: envNames[i.name] + '=' + path + '@' + i.digest }
  })
}

// Only an explicit registry "manifest unknown" or "name unknown" means
// missing. A timeout, denial or malformed response is never permission.
export function remoteDigest(result) {
  assert.ok(!result.error && !result.signal)
  if (result.status === 0) {
    assert.ok(Buffer.isBuffer(result.stdout) && result.stdout.length > 0)
    return 'sha256:' + hash(result.stdout)
  }
  const detail = String(result.stderr)
  if (result.status === 1 && /\b(?:manifest unknown|name unknown|MANIFEST_UNKNOWN|NAME_UNKNOWN)\b/i.test(detail) &&
      !/denied|unauthorized|forbidden|timeout|certificate|rate limit/i.test(detail)) return null
  throw Error('Unable to confirm tag availability')
}

export function publish(items, read, copy) {
  // Check the whole set before the first write and immediately before
  // each copy. A retry can complete an identical, partially pushed batch.
  const check = item => {
    const digest = read(item)
    assert.ok(digest === null || digest === item.digest, 'Existing commit tag does not match the verified index')
    return digest
  }
  for (const item of items) check(item)
  for (const item of items) {
    if (check(item) === null) copy(item)
    assert.equal(read(item), item.digest, 'Remote image index digest mismatch')
  }
}

function registry(items, auth) {
  const read = item => remoteDigest(spawnSync('skopeo',
    ['inspect', '--authfile', auth, '--raw', 'docker://' + item.ref], options))
  const copy = item => execFileSync('skopeo', ['copy', '--authfile', auth, '--all', '--preserve-digests',
    'oci:build/image-output/' + item.name, 'docker://' + item.ref], { ...options, timeout: 900_000 })
  publish(items, read, copy)
}

function resolve(env) {
  const head = execFileSync('git', ['rev-parse', 'HEAD'], options).toString().trim()
  const main = execFileSync('gh', ['api', 'repos/' + repository + '/git/ref/heads/main', '--jq', '.object.sha'], options).toString().trim()
  return trustedRun(target(env, head, main))
}

export function review(bytes, selected, run, attempt) {
  assert.equal(String(selected.run), run)
  assert.equal(String(selected.attempt), attempt)
  return verifyReceipt(bytes, selected)
}

async function main(mode, env) {
  assert.ok(['resolve', 'check', 'build', 'publish'].includes(mode))
  const selected = resolve(env)
  if (mode === 'resolve') {
    appendFileSync(env.GITHUB_OUTPUT, 'run=' + selected.run + '\nattempt=' + selected.attempt + '\n')
    return
  }
  const receipt = review(readFileSync(join(env.RUNNER_TEMP, 'verified-ci', 'acceptance.json')), selected, env.CI_RUN, env.CI_ATTEMPT)
  const count = Object.values(receipt.findings).reduce((n, v) => n + v, 0)
  if (count) console.log('::warning::CI reported advisories. Review main CI before approving development images.')
  const tag = 'sha-' + selected.commit
  if (mode === 'check') return
  const layouts = [ 'image-input', 'image-output', developmentNamespace, tag ]
  if (mode === 'build') await imageLayouts(['build', ...layouts])
  const index = await imageLayouts(['verify', ...layouts])
  const expected = mode === 'build' ? hash(canonical(index)) : env.IMAGE_SET_SHA256
  const items = plan(index, selected.commit, expected)
  if (mode === 'build') {
    appendFileSync(env.GITHUB_OUTPUT, 'digest=' + expected + '\n')
  } else {
    // Check the protected head and the latest successful attempt once
    // more after artifact verification, before touching the registry.
    assert.deepEqual(resolve(env), selected)
    registry(items, join(env.RUNNER_TEMP, 'observer-ghcr', 'auth.json'))
    writeFileSync('build/image-output/images.env', items.map(i => i.pinned).join('\n') + '\n', { flag: 'wx' })
  }
  appendFileSync(env.GITHUB_STEP_SUMMARY, [
    '## GHCR development images · ' + (mode === 'build' ? 'verified locally' : 'remote digests verified'),
    'Commit `' + selected.commit + '` · main CI #' + selected.run + ' attempt ' + selected.attempt +
      ' · findings across CI jobs ' + count, 'Linux amd64 and arm64 · development only · no release or version tag',
    ...items.map(i => '- `' + i.pinned + '`'), '',
  ].join('\n\n'))
}

if (import.meta.main) {
  try {
    await main(process.argv[2], process.env)
  } catch {
    // gh and skopeo diagnostics are untrusted and can contain credentials.
    console.error('GHCR step failed. Check the protected main revision, CI receipt, OCI artifacts, registry access and existing digests.')
    process.exitCode = 1
  }
}
