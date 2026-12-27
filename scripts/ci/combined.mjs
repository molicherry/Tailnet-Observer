// Validate the normalized Compose model, including interpolation/merge
// results. In this topology "host" means the isolated Full container.
import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'

export function checkCombined(model, expected, mode = 'shared') {
  assert.ok(['shared', 'independent'].includes(mode))
  const shared = mode === 'shared'
  const { core, server, manager, runner, derp } = model.services
  assert.deepEqual(Object.keys(model.services).sort(), ['core', 'derp', 'manager', 'runner', 'server'])
  const volumes = ['derp-state', 'local-api', 'manager-ipc', 'manager-state', 'relay-ipc', 'server-state', 'vpn-state']
  assert.deepEqual(Object.keys(model.volumes).sort(), volumes)
  const names = new Set()
  for (const [name, v] of Object.entries(model.volumes)) {
    assert.ok(!v.external && !v.driver_opts && (!v.driver || v.driver === 'local'))
    assert.ok(!names.has(v.name ?? name), 'Physical volumes must be distinct')
    names.add(v.name ?? name)
  }
  const serverImage = expected.OBSERVER_SERVER_IMAGE
  const relayImage = expected.OBSERVER_DERP_IMAGE
  assert.ok(serverImage && relayImage && serverImage !== relayImage)
  const check = (c, image, uid, entry, command) => {
    assert.equal(c.image, image)
    assert.equal(c.user, uid + ':' + uid)
    assert.deepEqual(c.cap_drop, ['ALL'])
    assert.deepEqual(c.security_opt, ['no-new-privileges:true'])
    assert.ok(!c.privileged && !c.ports && !c.expose && !c.volumes_from &&
      !c.environment && !c.env_file && !c.secrets && !c.configs && !c.build && !c.userns_mode && !c.platform &&
      !c.extra_hosts && !c.group_add && !c.device_cgroup_rules && !c.sysctls && !c.profiles &&
      !c.post_start && !c.pre_stop && !c.healthcheck && !c.links && !c.ipc)
    // Compose may spell inherited image defaults as null. [] overrides
    // those defaults and must still fail this comparison.
    assert.deepEqual(c.entrypoint ?? undefined, entry && ['/usr/local/bin/' + entry])
    assert.deepEqual(c.command ?? undefined, command)
    if (uid !== 0) assert.ok(c.read_only && !c.cap_add && !c.devices)
    const onCore = c === server || (c === derp && shared)
    if (onCore) {
      assert.equal(c.pid, 'service:core')
      assert.deepEqual(Object.keys(c.depends_on), ['core'])
    } else assert.ok(!c.depends_on && !c.pid)
    if (c === core || (c === derp && !shared)) {
      assert.ok(!c.network_mode)
      assert.deepEqual(Object.keys(c.networks ?? {}), ['default'])
    } else {
      assert.equal(c.network_mode, onCore ? 'service:core' : 'none')
      assert.ok(!c.networks)
    }
  }
  for (const n of Object.values(model.networks ?? {})) {
    assert.ok(!n.external && !n.driver_opts && (!n.driver || n.driver === 'bridge'))
  }
  check(core, serverImage, 0, 'tailscaled', ['--tun=tailscale0', '--statedir=/var/lib/observer-tailscaled', '--socket=/run/tailscale/tailscaled.sock', '--port=0'])
  check(server, serverImage, 10002)
  check(manager, relayImage, 10004, 'observer-derp-manager', ['serve', '10002', '10005', 'primary'])
  check(runner, relayImage, 10005, 'observer-derp-runner', ['serve', 'primary'])
  check(derp, relayImage, 10006, undefined, shared ? ['serve', 'host', 'primary', '10005'] : undefined)
  assert.ok(core.init)
  assert.deepEqual(core.cap_add.slice().sort(), ['NET_ADMIN', 'NET_RAW'])
  assert.equal(core.devices.length, 1)
  const device = core.devices[0]
  if (typeof device === 'string') assert.equal(device, '/dev/net/tun:/dev/net/tun')
  else {
    assert.equal(device.source, '/dev/net/tun')
    assert.equal(device.target, '/dev/net/tun')
  }
  const mounts = c => c.volumes.map(v => {
    assert.equal(v.type, 'volume')
    assert.ok(!v.volume?.subpath && !v.volume?.nocopy)
    return [v.source, v.target, Boolean(v.read_only)]
  }).sort()
  assert.deepEqual(mounts(core), [['local-api', '/run/tailscale', false], ['vpn-state', '/var/lib/observer-tailscaled', false]])
  assert.deepEqual(mounts(server), [['local-api', '/run/tailscale', true], ['manager-ipc', '/run/observer-manager', true], ['server-state', '/var/lib/observer-server', false]])
  assert.deepEqual(mounts(manager), [['manager-ipc', '/run/observer-manager', false], ['manager-state', '/var/lib/observer-manager', false]])
  assert.deepEqual(mounts(runner), [['manager-ipc', '/run/observer-manager', true], ['relay-ipc', '/run/observer-relay', true]])
  const relayMounts = [['derp-state', '/var/lib/observer-derp', false], ['relay-ipc', '/run/observer-relay', false]]
  if (shared) relayMounts.push(['local-api', '/run/tailscale', true])
  assert.deepEqual(mounts(derp), relayMounts.sort())
}

if (import.meta.main) {
  checkCombined(JSON.parse(readFileSync(0, 'utf8')), process.env, process.argv[2])
  console.log('Two products, five isolated roles. Only the core receives VPN capabilities.')
}
