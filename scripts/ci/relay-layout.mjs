// Validate the merged optional bridge and the remote pull-only deployment.
import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'
import { isAbsolute } from 'node:path'
import { isIPv4 } from 'node:net'
import { checkCombined } from './combined.mjs'

const allowed = new Set([
  'cap_drop', 'command', 'entrypoint', 'image', 'networks', 'network_mode', 'read_only',
  'restart', 'security_opt', 'stop_grace_period', 'tmpfs', 'user', 'volumes',
])

// Reject malformed pins before comparing commands. In particular, a login
// key or URL accidentally provided as a public pin must never appear in a diff.
function checkPin(pin, role) {
  const parts = typeof pin === 'string' ? pin.split('@') : []
  const [name, addr, node, pub] = parts
  const second = Number(addr?.split('.')[1])
  const digest = s => s?.length === 64 && /^[a-f0-9]{64}$/.test(s)
  assert.ok(parts.length === 4 && name === role && isIPv4(addr) &&
    addr.startsWith('100.') && second >= 64 && second < 128 &&
    digest(node) && digest(pub), 'Expected a public Tailnet identity pin')
}

function relayRole(c, env, uid, cmd, network, socket, state) {
  const inCore = network === 'service:core'
  assert.ok(Object.keys(c).every(key => allowed.has(key) || (inCore && ['pid', 'depends_on'].includes(key))))
  assert.ok(env.OBSERVER_DERP_IMAGE)
  assert.equal(c.image, env.OBSERVER_DERP_IMAGE)
  assert.equal(c.user, uid + ':' + uid)
  assert.equal(c.read_only, true)
  assert.deepEqual(c.cap_drop, ['ALL'])
  assert.deepEqual(c.security_opt, ['no-new-privileges:true'])
  assert.deepEqual(c.tmpfs, ['/tmp:rw,noexec,nosuid,nodev,mode=1777,size=32m'])
  assert.equal(c.entrypoint ?? undefined, undefined)
  assert.ok(Array.isArray(c.command) && c.command.length === cmd.length &&
    c.command.every((item, i) => item === cmd[i]), 'Unexpected relay arguments')
  if (inCore) {
    assert.equal(c.network_mode, 'service:core')
    assert.equal(c.pid, 'service:core')
    assert.deepEqual(Object.keys(c.depends_on), ['core'])
    assert.equal(c.networks, undefined)
  } else if (network === null) {
    assert.equal(c.network_mode, 'none')
    assert.equal(c.networks, undefined)
  } else {
    assert.equal(c.network_mode, undefined)
    assert.deepEqual(c.networks, { [network]: null })
  }
  assert.equal(c.volumes.length, inCore ? 3 : 2)
  const byTarget = t => c.volumes.find(v => v.target === t)
  if (inCore) {
    const api = byTarget('/run/tailscale')
    assert.equal(api.type, 'volume')
    assert.equal(api.source, 'local-api')
    assert.ok(api.read_only && !api.volume?.nocopy && !api.volume?.subpath)
  }
  const ipc = byTarget('/run/observer-' + socket)
  const directory = byTarget('/var/lib/observer-derp')
  assert.equal(ipc.type, 'volume')
  assert.equal(ipc.source, socket + '-ipc')
  assert.equal(Boolean(ipc.read_only), uid !== 10006)
  assert.ok(!ipc.volume?.nocopy && !ipc.volume?.subpath && !directory.read_only)
  if (uid === 10006) {
    assert.equal(directory.type, 'volume')
    assert.equal(directory.source, 'derp-state')
    assert.ok(!directory.volume?.nocopy && !directory.volume?.subpath)
  } else {
    assert.equal(directory.type, 'bind')
    assert.ok(isAbsolute(state) && directory.source === state)
    assert.ok(!directory.bind?.create_host_path && !directory.bind?.propagation)
  }
}

export function checkRemoteLayout(model, env, role) {
  const { services, volumes, networks } = model
  assert.ok(['hub', 'hub-independent', 'site', 'site-dual'].includes(role))
  const single = role === 'site' || role === 'hub'
  const hub = role.startsWith('hub')
  const net = hub ? 'bridge-transport' : 'pull-transport'
  assert.deepEqual(Object.keys(networks).sort(), single ? ['default'] : [net, 'default'].sort())
  for (const n of Object.values(networks)) {
    assert.ok(!n.external && !n.driver_opts && (!n.driver || n.driver === 'bridge'))
  }
  if (!single) assert.notEqual(networks.default.name, networks[net].name)
  const name = env.OBSERVER_RELAY_NAME
  assert.match(name, /^[a-z][a-z0-9-]{0,39}$/)
  assert.ok(!['primary', 'manager'].includes(name))
  if (hub) {
    const base = structuredClone(model)
    delete base.services.bridge
    assert.deepEqual(base.services.manager.command, ['serve', '10002', '10005', 'primary', '10007'])
    base.services.manager.command.pop()
    checkCombined(base, env, single ? 'shared' : 'independent')
    checkPin(env.OBSERVER_RUNNER_PIN, name)
    relayRole(services.bridge, env, 10007, ['bridge', single ? 'host' : 'private', 'manager', env.OBSERVER_RUNNER_PIN],
      single ? 'service:core' : net, 'manager', env.OBSERVER_BRIDGE_STATE)
  } else {
    assert.deepEqual(Object.keys(services).sort(), ['derp', 'pull'])
    assert.deepEqual(Object.keys(volumes).sort(), ['derp-state', 'relay-ipc'])
    for (const v of Object.values(volumes)) assert.ok(!v.external && !v.driver_opts && (!v.driver || v.driver === 'local'))
    assert.notEqual(volumes['derp-state'].name, volumes['relay-ipc'].name)
    checkPin(env.OBSERVER_MANAGER_PIN, 'manager')
    const serve = ['serve', 'private', name, '10005']
    if (single) serve.push(env.OBSERVER_MANAGER_PIN)
    relayRole(services.derp, env, 10006, serve, 'default', 'relay')
    relayRole(services.pull, env, 10005, ['pull', single ? 'shared' : 'private', name, env.OBSERVER_MANAGER_PIN],
      single ? null : net, 'relay', env.OBSERVER_PULL_STATE)
  }
}

if (import.meta.main) {
  checkRemoteLayout(JSON.parse(readFileSync(0, 'utf8')), process.env, process.argv[2])
  console.log('Private DERP roles, socket permissions and mounts verified.')
}
