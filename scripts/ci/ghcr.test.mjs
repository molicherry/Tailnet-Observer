import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { checkCombined } from './combined.mjs'
import { checkImageTag } from './docker.mjs'
import { bytes, imageIndex } from './fixtures.mjs'
import { plan, publish, remoteDigest, review, target } from './ghcr.mjs'
import { developmentNamespace, roles } from './image-index.mjs'
import { canonical, hash } from './manifest.mjs'

const commit = 'a'.repeat(40)
const repository = 'molicherry/Tailnet-Observer'
const tag = 'sha-' + commit
const event = { GITHUB_REPOSITORY: repository, GITHUB_EVENT_NAME: 'workflow_dispatch', GITHUB_REF: 'refs/heads/main',
  GITHUB_REF_PROTECTED: 'true', GITHUB_SHA: commit }
const file = name => readFileSync(new URL('../../' + name, import.meta.url), 'utf8').replaceAll('\r\n', '\n')
const index = { ...imageIndex(tag, Object.keys(roles)), namespace: developmentNamespace }
const items = plan(index, commit, hash(canonical(index)))

test('GHCR is manual, gated by the same protected main SHA, job set and exact CI attempt', () => {
  const selected = { ...target(event, commit, commit), run: 99, attempt: 2 }
  const proof = { ...selected, ref: event.GITHUB_REF, event: 'push' }
  assert.equal(review(bytes(proof), selected, '99', '2').commit, commit)
  for (const change of [{ GITHUB_EVENT_NAME: 'push' }, { GITHUB_EVENT_NAME: 'pull_request' }, { GITHUB_REF_PROTECTED: 'false' },
    { GITHUB_REF: 'refs/tags/v0.1.0' }, { GITHUB_REPOSITORY: 'fork/Tailnet-Observer' }, { GITHUB_SHA: 'b'.repeat(40) }]) {
    assert.throws(() => target({ ...event, ...change }, commit, commit))
  }
  assert.throws(() => target(event, commit, 'b'.repeat(40)))
  assert.throws(() => review(bytes(proof), selected, '99', '1'))
  assert.throws(() => review(bytes({ ...proof, commit: 'b'.repeat(40) }), selected, '99', '2'))
  assert.throws(() => review(bytes({ ...proof, event: 'workflow_dispatch' }), selected, '99', '2'))
  const workflow = file('.github/workflows/ghcr.yml')
  assert.equal(workflow.split('\non:\n')[1].split('\npermissions:')[0].trim(), 'workflow_dispatch:')
  assert.equal(workflow.match(/: write\b/g)?.length, 1)
  assert.equal(workflow.match(/digest-mismatch: error/g)?.length, 3)
  assert.ok(workflow.includes('artifact-ids: ${{ needs.build.outputs.artifact }}'))
  assert.doesNotMatch(workflow, /secrets\.|write-all|--push|pull_request_target|git push|gh release|--tls-verify=false/)
  const [build, push] = workflow.split('\n  publish:')
  assert.doesNotMatch(build, /packages: write|skopeo login/)
  assert.match(push, /needs: build/)
  assert.match(push, /environment: ghcr-development/)
  assert.match(push, /packages: write/)
  assert.match(push, /--password-stdin ghcr\.io/)
  assert.doesNotMatch(push, /npm |go run|docker buildx/)
  for (const line of workflow.split('\n').filter(l => l.includes('uses: '))) {
    assert.match(line, /uses: actions\/[a-z-]+@[a-f0-9]{40} # v\d+$/)
  }
})

test('only the four verified dual-platform development images have GHCR destinations', () => {
  assert.equal(items.length, 4)
  checkImageTag(developmentNamespace, tag)
  for (const item of items) {
    assert.equal(item.ref, developmentNamespace + '/' + item.name + ':' + tag)
    assert.match(item.pinned, /^OBSERVER_[A-Z_]+_IMAGE=ghcr\.io\/molicherry\/tailnet-observer\/observer-[a-z-]+@sha256:[a-f0-9]{64}$/)
  }
  for (const value of ['latest', 'stable', 'sha-' + '0'.repeat(40), tag.slice(1), tag + '/dev']) {
    assert.throws(() => checkImageTag(developmentNamespace, value))
  }
  assert.throws(() => checkImageTag('registry.example.invalid/observer', tag))
  assert.throws(() => plan(index, commit, '0'.repeat(64)))
  for (const change of [
    i => { i.namespace = 'registry.example.invalid/other' },
    i => { i.tag = 'v0.7.0' }, i => { i.images.shift() },
    i => { delete i.images[1].platforms['linux/arm64'] },
    i => { i.images[0].name = '../other' },
  ]) {
    const copy = structuredClone(index)
    change(copy)
    assert.throws(() => plan(copy, commit, hash(canonical(copy))))
  }
  assert.ok(file('deploy/docker/Dockerfile').includes('org.opencontainers.image.source="https://github.com/' + repository + '"'))
})

test('registry errors and existing tags fail closed. Retry uploads only missing digests', () => {
  const missing = { status: 1, stderr: Buffer.from('manifest unknown') }
  assert.equal(remoteDigest(missing), null)
  assert.equal(remoteDigest({ status: 0, stdout: Buffer.from('raw') }), 'sha256:' + hash('raw'))
  for (const err of [{ status: 2 }, { signal: 'SIGTERM' }, { error: Error() }, { stderr: 'unauthorized: manifest unknown' },
    { stderr: 'TLS handshake timeout' }, { status: 0, stdout: Buffer.alloc(0) }]) {
    assert.throws(() => remoteDigest({ ...missing, ...err }))
  }
  const remote = new Map()
  const read = item => remote.get(item.ref) ?? null
  let writes = 0
  const write = item => { writes++; remote.set(item.ref, item.digest) }
  remote.set(items.at(-1).ref, 'sha256:' + hash('conflict'))
  assert.throws(() => publish(items, read, write))
  assert.equal(writes, 0)
  remote.clear()
  assert.throws(() => publish(items, read, item => {
    if (writes === 2) throw Error('offline')
    write(item)
  }))
  assert.equal(writes, 2)
  publish(items, read, write)
  publish(items, read, write)
  assert.equal(writes, 4)
  remote.clear()
  assert.throws(() => publish(items, read, item => remote.set(item.ref, 'wrong')))
  // A tag that appears between initial preflight and its copy blocks the write.
  let reads = 0
  assert.throws(() => publish(items, () => ++reads > items.length ? 'racing' : null, write))
  assert.equal(writes, 4)
})

test('combined service has only the isolated core namespace, one read-only API mount and its private volume', () => {
  const doc = file('deploy/docker/compose.yml')
  const [core, server] = doc.split('\n  server:\n')
  assert.doesNotMatch(doc, /privileged:|ports:|docker\.sock|: host\b|\/var\/run\/|\.\.\//)
  assert.match(core, /init: true/)
  assert.match(server, /pid: service:core/)
  assert.match(server, /network_mode: service:core/)
  assert.doesNotMatch(server.split('\nvolumes:')[0], /cap_add:|\/var\/lib\/observer-tailscaled|devices:|vpn-state/)
  assert.ok(file('.github/workflows/ci.yml').includes('compose.yml config --format json | node scripts/ci/combined.mjs'))
  const common = { cap_drop: ['ALL'], security_opt: ['no-new-privileges:true'] }
  const shared = { type: 'volume', source: 'local-api', target: '/run/tailscale' }
  const expected = { OBSERVER_SERVER_IMAGE: 'server', OBSERVER_FULL_CORE_IMAGE: 'core' }
  const good = {
    volumes: { 'vpn-state': {}, 'local-api': {}, 'server-state': {} },
    services: {
      core: { ...common, image: 'core', init: true, cap_add: ['NET_RAW', 'NET_ADMIN'], devices: ['/dev/net/tun:/dev/net/tun'],
        volumes: [shared, { type: 'volume', source: 'vpn-state', target: '/var/lib/observer-tailscaled' }] },
      server: { ...common, image: 'server', user: '10002:10002', read_only: true, depends_on: { core: {} },
        network_mode: 'service:core', pid: 'service:core', volumes: [{ ...shared, read_only: true },
          { type: 'volume', source: 'server-state', target: '/var/lib/observer-server' }] },
    },
  }
  checkCombined(good, expected)
  for (const change of [
    s => { s.server.pid = 'host' }, s => { s.core.init = false }, s => { s.server.volumes[0].read_only = false },
    s => { s.server.volumes[1].source = 'vpn-state' }, s => { s.server.user = '0:0' },
    s => { s.server.ports = [8080] }, s => { s.core.network_mode = 'host' }, s => { s.server.cap_add = ['NET_ADMIN'] },
  ]) {
    const copy = structuredClone(good)
    change(copy.services)
    assert.throws(() => checkCombined(copy, expected))
  }
})
