// Validate the normalized Compose model, including interpolation/merge
// results. In this topology "host" means the isolated Full container.
import { strict as assert } from 'node:assert'
import { readFileSync } from 'node:fs'

export function checkCombined(model, expected) {
  assert.deepEqual(Object.keys(model.services).sort(), ['core', 'server'])
  assert.deepEqual(Object.keys(model.volumes).sort(), ['local-api', 'server-state', 'vpn-state'])
  for (const v of Object.values(model.volumes)) {
    assert.ok(!v.external && !v.driver_opts && (!v.driver || v.driver === 'local'))
  }
  const { core, server } = model.services
  assert.equal(core.image, expected.OBSERVER_FULL_CORE_IMAGE)
  assert.equal(server.image, expected.OBSERVER_SERVER_IMAGE)
  for (const c of [core, server]) {
    assert.deepEqual(c.cap_drop, ['ALL'])
    assert.deepEqual(c.security_opt, ['no-new-privileges:true'])
    assert.ok(!c.privileged && !c.ports && !c.expose && !c.volumes_from && !c.entrypoint && !c.command &&
      !c.environment && !c.env_file && !c.secrets && !c.configs && !c.build && !c.userns_mode && !c.platform &&
      !c.extra_hosts && !c.group_add && !c.device_cgroup_rules && !c.sysctls && !c.profiles)
  }
  assert.ok(core.init && !core.pid && !core.network_mode && !core.user)
  assert.deepEqual(core.cap_add.slice().sort(), ['NET_ADMIN', 'NET_RAW'])
  assert.equal(core.devices.length, 1)
  const device = core.devices[0]
  if (typeof device === 'string') assert.equal(device, '/dev/net/tun:/dev/net/tun')
  else {
    assert.equal(device.source, '/dev/net/tun')
    assert.equal(device.target, '/dev/net/tun')
  }
  assert.equal(server.user, '10002:10002')
  assert.equal(server.pid, 'service:core')
  assert.equal(server.network_mode, 'service:core')
  assert.ok(server.read_only && !server.networks && !server.devices && !server.cap_add)
  assert.deepEqual(Object.keys(server.depends_on), ['core'])
  const mounts = c => c.volumes.map(v => {
    assert.equal(v.type, 'volume')
    assert.ok(!v.volume?.subpath)
    return [v.source, v.target, Boolean(v.read_only)]
  }).sort()
  assert.deepEqual(mounts(core), [['local-api', '/run/tailscale', false], ['vpn-state', '/var/lib/observer-tailscaled', false]])
  assert.deepEqual(mounts(server), [['local-api', '/run/tailscale', true], ['server-state', '/var/lib/observer-server', false]])
}

if (import.meta.main) {
  checkCombined(JSON.parse(readFileSync(0, 'utf8')), process.env)
  console.log('Full and Server share the isolated core. Credentials and capabilities remain separate.')
}
