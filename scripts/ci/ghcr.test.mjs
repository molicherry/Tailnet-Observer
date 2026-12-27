import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { checkCombined } from './combined.mjs'
import { checkRemoteLayout } from './relay-layout.mjs'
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

test('only the two verified dual-platform development images have GHCR destinations', () => {
  assert.deepEqual(items.map(i => i.name), ['observer-server', 'observer-derp'])
  assert.deepEqual(items.map(i => i.pinned.split('=')[0]), ['OBSERVER_SERVER_IMAGE', 'OBSERVER_DERP_IMAGE'])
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
    if (writes === 1) throw Error('offline')
    write(item)
  }))
  assert.equal(writes, 1)
  publish(items, read, write)
  publish(items, read, write)
  assert.equal(writes, 2)
  remote.clear()
  assert.throws(() => publish(items, read, item => remote.set(item.ref, 'wrong')))
  // A tag that appears between initial preflight and its copy blocks the write.
  let reads = 0
  assert.throws(() => publish(items, () => ++reads > items.length ? 'racing' : null, write))
  assert.equal(writes, 2)
})

test('the two default products have five separately constrained roles and no control-plane network', () => {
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
  const expected = { OBSERVER_SERVER_IMAGE: 'server', OBSERVER_DERP_IMAGE: 'relay' }
  const mount = (source, target, read_only = false) => ({ type: 'volume', source, target, read_only })
  const reduced = { ...common, image: 'relay', read_only: true }
  const good = {
    volumes: { 'vpn-state': {}, 'local-api': {}, 'server-state': {}, 'manager-state': {}, 'derp-state': {},
      'manager-ipc': {}, 'relay-ipc': {} },
    services: {
      core: { ...common, image: 'server', user: '0:0', init: true, cap_add: ['NET_RAW', 'NET_ADMIN'],
        devices: ['/dev/net/tun:/dev/net/tun'], entrypoint: ['/usr/local/bin/tailscaled'], networks: { default: null },
        command: ['--tun=tailscale0', '--statedir=/var/lib/observer-tailscaled', '--socket=/run/tailscale/tailscaled.sock', '--port=0'],
        volumes: [shared, mount('vpn-state', '/var/lib/observer-tailscaled')] },
      server: { ...common, image: 'server', user: '10002:10002', read_only: true, depends_on: { core: {} },
        network_mode: 'service:core', pid: 'service:core', volumes: [{ ...shared, read_only: true },
          mount('server-state', '/var/lib/observer-server'), mount('manager-ipc', '/run/observer-manager', true)] },
      manager: { ...reduced, network_mode: 'none', user: '10004:10004', entrypoint: ['/usr/local/bin/observer-derp-manager'],
        command: ['serve', '10002', '10005', 'primary'],
        volumes: [mount('manager-ipc', '/run/observer-manager'), mount('manager-state', '/var/lib/observer-manager')] },
      runner: { ...reduced, network_mode: 'none', user: '10005:10005', entrypoint: ['/usr/local/bin/observer-derp-runner'],
        command: ['serve', 'primary'],
        volumes: [mount('manager-ipc', '/run/observer-manager', true), mount('relay-ipc', '/run/observer-relay', true)] },
      derp: { ...reduced, networks: { default: null }, user: '10006:10006', command: null, entrypoint: null,
        volumes: [mount('derp-state', '/var/lib/observer-derp'), mount('relay-ipc', '/run/observer-relay')] },
    },
  }
  const independent = structuredClone(good)
  checkCombined(independent, expected, 'independent')
  delete good.services.derp.networks
  Object.assign(good.services.derp, { network_mode: 'service:core', pid: 'service:core', depends_on: { core: {} },
    command: ['serve', 'host', 'primary', '10005'] })
  good.services.derp.volumes.push(mount('local-api', '/run/tailscale', true))
  checkCombined(good, expected)
  assert.throws(() => checkCombined(independent, expected))
  assert.throws(() => checkCombined(good, expected, 'independent'))
  const remote = {
    ...expected, OBSERVER_RELAY_NAME: 'west', OBSERVER_PULL_STATE: '/isolated/pull', OBSERVER_BRIDGE_STATE: '/isolated/bridge',
    OBSERVER_MANAGER_PIN: 'manager@100.64.0.11@' + 'a'.repeat(64) + '@' + 'b'.repeat(64),
    OBSERVER_RUNNER_PIN: 'west@100.64.0.10@' + 'c'.repeat(64) + '@' + 'd'.repeat(64),
  }
  const tmpfs = ['/tmp:rw,noexec,nosuid,nodev,mode=1777,size=32m']
  const bind = source => ({ target: '/var/lib/observer-derp', source, type: 'bind', bind: {} })
  const network = role => ({ default: { name: role + '-default' }, [role + '-transport']: { name: role + '-transport' } })
  const hub = structuredClone(independent)
  hub.networks = network('bridge')
  hub.services.manager.command.push('10007')
  hub.services.bridge = { ...reduced, tmpfs, user: '10007:10007', networks: { 'bridge-transport': null },
    command: ['bridge', 'private', 'manager', remote.OBSERVER_RUNNER_PIN],
    volumes: [bind(remote.OBSERVER_BRIDGE_STATE), mount('manager-ipc', '/run/observer-manager', true)] }
  const site = {
    networks: network('pull'),
    volumes: { 'derp-state': { name: 'west-derp' }, 'relay-ipc': { name: 'west-ipc' } },
    services: {
      derp: { ...independent.services.derp, tmpfs, command: ['serve', 'private', 'west', '10005'] },
      pull: { ...reduced, tmpfs, user: '10005:10005', networks: { 'pull-transport': null },
        command: ['pull', 'private', 'west', remote.OBSERVER_MANAGER_PIN],
        volumes: [bind(remote.OBSERVER_PULL_STATE), mount('relay-ipc', '/run/observer-relay', true)] },
    },
  }
  const dedicatedHub = structuredClone(hub)
  checkRemoteLayout(dedicatedHub, remote, 'hub-independent')
  assert.throws(() => checkRemoteLayout(dedicatedHub, remote, 'hub'))
  delete hub.networks['bridge-transport']
  hub.services.derp = structuredClone(good.services.derp)
  delete hub.services.bridge.networks
  Object.assign(hub.services.bridge, { network_mode: 'service:core', pid: 'service:core', depends_on: { core: {} } })
  hub.services.bridge.command[1] = 'host'
  hub.services.bridge.volumes.push(mount('local-api', '/run/tailscale', true))
  const dual = structuredClone(site)
  delete site.networks['pull-transport']
  delete site.services.pull.networks
  site.services.pull.network_mode = 'none'
  site.services.pull.command[1] = 'shared'
  site.services.derp.command.push(remote.OBSERVER_MANAGER_PIN)
  checkRemoteLayout(dual, remote, 'site-dual')
  assert.throws(() => checkRemoteLayout(dual, remote, 'site'))
  assert.throws(() => checkRemoteLayout(site, remote, 'site-dual'))
  checkRemoteLayout(hub, remote, 'hub')
  checkRemoteLayout(site, remote, 'site')
  for (const mutation of [
    pin => pin + '@extra', pin => pin + '\n', pin => pin.slice(0, -1), pin => pin.replace('100.64.0.11', '192.0.2.9'),
    pin => pin.replace('100.64.', '100.63.'), pin => pin.replace('100.64.', '100.128.'), pin => pin.replace('100.64.', '100.064.'),
    pin => pin.replace('manager', 'wrong-name'), pin => pin.slice(0, -1) + 'G',
  ]) {
    const candidate = structuredClone(site)
    const bad = mutation(remote.OBSERVER_MANAGER_PIN)
    candidate.services.derp.command[4] = candidate.services.pull.command[3] = bad
    assert.throws(() => checkRemoteLayout(candidate, { ...remote, OBSERVER_MANAGER_PIN: bad }, 'site'), /public Tailnet identity/)
  }
  for (const [role, source, change] of [
    ['site', site, s => { s.pull.network_mode = 'host' }],
    ['site', site, s => { s.pull.networks = { default: null } }],
    ['site', site, s => { s.pull.command[1] = 'private' }],
    ['site', site, s => { s.derp.command[4] = remote.OBSERVER_RUNNER_PIN }],
    ['site', site, s => { s.pull.volumes.push(mount('derp-state', '/vpn', true)) }],
    ['site-dual', dual, s => { s.pull.networks = { default: null } }],
    ['site-dual', dual, s => { s.pull.command[1] = 'shared' }],
    ['site', site, s => { s.pull.volumes[1].read_only = false }],
    ['site', site, s => { s.pull.command[3] = remote.OBSERVER_RUNNER_PIN }],
    ['site', site, s => { s.derp.command[2] = 'primary' }],
    ['site', site, s => { s.derp.volumes[0].source = 'relay-ipc' }],
    ['site', site, s => { s.pull.volumes[0].source = '/etc' }],
    ['site', site, s => { s.pull.volumes[0].bind.create_host_path = true }],
    ['site', site, s => { s.pull.environment = { SECRET: 'unsafe' } }],
    ['hub-independent', dedicatedHub, s => { s.bridge.networks = { default: null } }],
    ['hub', hub, s => { s.bridge.pid = 'host' }],
    ['hub', hub, s => { s.bridge.network_mode = 'host' }],
    ['hub', hub, s => { s.bridge.volumes[2].read_only = false }],
    ['hub', hub, s => { s.bridge.volumes[2].source = 'vpn-state' }],
    ['hub', hub, s => { s.manager.command[4] = '10002' }],
    ['hub', hub, s => { s.bridge.user = '0:0' }],
    ['hub', hub, s => { s.bridge.ports = [33434] }],
    ['hub', hub, s => { s.bridge.networks = { default: null } }],
    ['hub', hub, s => { s.bridge.volumes.push(mount('manager-state', '/var/lib/observer-manager')) }],
  ]) {
    const invalid = structuredClone(source)
    change(invalid.services)
    assert.throws(() => checkRemoteLayout(invalid, remote, role))
  }
  const alias = structuredClone(good)
  alias.volumes['manager-state'].name = alias.volumes['server-state'].name = 'same'
  assert.throws(() => checkCombined(alias, expected))
  for (const change of [
    s => { s.derp.pid = 'host' }, s => { s.derp.network_mode = 'host' },
    s => { s.derp.volumes[2].read_only = false }, s => { s.derp.volumes[2].source = 'vpn-state' },
    s => { s.derp.command = [] }, s => { s.server.entrypoint = [] },
    s => { s.derp.ports = [33433] }, s => { s.derp.user = '10005:10005' }, s => { s.derp.volumes[0].target = '/var/run/docker.sock' },
    s => { s.runner.network_mode = 'host' }, s => { s.runner.volumes[1].read_only = false }, s => { s.runner.user = '10004:10004' },
    s => { s.manager.networks = { 'observer-origin': {} } }, s => { s.manager.command[1] = '10004' },
    s => { s.manager.environment = { UNEXPECTED: 'x' } }, s => { s.derp.profiles = ['opt-in'] },
    s => { s.server.volumes[2].read_only = false }, s => { delete s.runner },
    s => { s.server.pid = 'host' }, s => { s.core.init = false }, s => { s.server.volumes[0].read_only = false },
    s => { s.server.volumes[1].source = 'vpn-state' }, s => { s.server.user = '0:0' },
    s => { s.server.ports = [8080] }, s => { s.core.network_mode = 'host' }, s => { s.server.cap_add = ['NET_ADMIN'] },
  ]) {
    const copy = structuredClone(good)
    change(copy.services)
    assert.throws(() => checkCombined(copy, expected))
  }
})
