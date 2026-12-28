import test from 'node:test'
import assert from 'node:assert/strict'
import { underlayFixture } from './underlay-fixture.mjs'
import { networkClues } from '../src/underlay.ts'
import { pathPanel } from '../src/paths.ts'
import { connectionView } from '../src/links.ts'

const sample = () => underlayFixture({
  controls: { shields: false }, network: { state: 'Running', active: 3, peers: 3, expired: 0 },
  connections: { rows: ['direct_ipv4', 'direct_ipv6', 'derp'].map((path, i) => ({
    name: ['studio-pc', 'home-nas', 'travel-laptop'][i], slot: 'ABC'[i].repeat(16), active: true, online: true, path,
  })), measured: true },
})

const check = report => {
  const links = connectionView(report, true)
  return networkClues(report, links, pathPanel(report, links))
}

test('underlay-1 separates the scoped candidate path from an observed change', () => {
  const [changed, direct] = check(sample())
  assert.equal(changed.kind, 'R04')
  assert.equal(changed.name, 'studio-pc')
  assert.equal(changed.route, 'IPv4 直连')
  assert.equal(direct.kind, 'R03')
  assert.equal(direct.relay, 'home-nas')
  assert.equal(direct.trials, 8)
  assert.equal(direct.replies, 9)
  for (const change of [
    v => delete v.transport, v => delete v.controls, v => delete v.environment,
    v => v.network.state = 'Stopped', v => v.environment.udp6 = 'unknown',
    v => v.connections.measured = false, v => v.controls.shields = true,
  ]) {
    const v = sample()
    change(v)
    assert.deepEqual(check(v), [], change.toString())
  }
})

test('R03 requires a fresh automatic comparison, both STUN attempts and a usable control', () => {
  for (const change of [
    (v, p) => p.mode = 'manual', (v, p) => p.mode = 'assist',
    (v, p) => p.updated -= 4, (v, p) => p.updated += 2,
    (v, p) => p.direct.sent = 5, (v, p) => p.direct = { sent: 10, replies: 1, loss_pct: 90, rtt_ms: 35 },
    (v, p) => p.relays[0].quality = { sent: 4, replies: 4, loss_pct: 0, rtt_ms: 40 },
    v => v.environment.at = '2026-12-01T07:16:02.999999999Z',
    v => v.transport.devices[2].online = false, v => v.transport.devices[1].online = false,
    v => v.environment.udp4 = 'unknown', v => v.connections.rows[2].online = false,
  ]) {
    const v = sample()
    change(v, v.transport.paths[0])
    assert.ok(!check(v).some(c => c.kind === 'R03'), change.toString())
  }
})

test('R04 rejects evidence outside the actual change or across discontinuities', () => {
  for (const change of [
    (r, c) => c.direct = c.start, (r, c) => c.confirmed = c.since,
    (r, c) => c.reply = c.confirmed, (r, c) => c.noReply = c.switch,
    (r, c) => c.since = c.start, (r, c) => c.switch = c.since,
    (r, c) => c.confirmed = '2026-12-01T07:16:33.000000001Z',
    (r, c) => c.reply = '2026-12-01T07:11:33Z',
    r => r.changes[0].from = 'derp', r => r.online = false, r => r.exit = true,
    r => delete r.changes,
  ]) {
    const v = sample(), r = v.connections.rows[0]
    change(r, r.ipv6)
    assert.ok(!check(v).some(c => c.kind === 'R04'), change.toString())
  }
})
