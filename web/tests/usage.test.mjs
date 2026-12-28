import assert from 'node:assert/strict'
import test from 'node:test'
import { projectNetwork, filterNetwork } from '../src/network.ts'
import { networkOverview } from '../src/networkOverview.ts'
import { uploadRows, usageRows } from '../src/usage.ts'

const now = Date.UTC(2026, 4, 1)
const iso = delta => new Date(now + delta).toISOString()
const traffic = { start: iso(-30000), end: iso(0), covered_ms: 30000, rx_packets: '1', tx_packets: '2', tx_bytes: '5', rx_bytes: '6' }
const reports = { start: iso(-20000), last: iso(-5000), end: iso(0), bytes: '104', requests: 2 }
function source(local) {
  return { node_id: local ? 'host' : 'peer', agent_id: local ? 'one' : 'two', mode: 'agent-full', local, sampled_at: iso(0),
    fresh_until: iso(30000), registered: true, reports,
    links: [{ target: local ? 'peer' : 'host', activity: 'active', observer_server: !local, traffic_purpose: 'mixed' }],
    usage: [{ purpose: 'mixed', directions: 1, measured: 1, traffic }] }
}
const snapshot = { receiver_mode: 'host', server_time: iso(0), sources: [source(true), source(false)] }
test('host is one vertex with two mixed directions and no invented business traffic', () => {
  const g = projectNetwork(snapshot, now)
  assert.equal(g.nodes.length, 2)
  assert.equal(g.nodes.find(n => n.id === 'host').hostReceiver, true)
  assert.deepEqual(g.edges.map(e => e.purpose), ['mixed', 'mixed'])
  assert.equal(networkOverview(g, now).business.length, 0)
  assert.equal(filterNetwork(g, '', 'all', false).edges.length, 0)
  assert.equal(projectNetwork({ ...snapshot, sources: [source(true)] }, now).nodes.find(n => n.id === 'host').hostReceiver, true)
})
test('group rows remain separate, verified and current', () => {
  const rows = usageRows(snapshot, now)
  assert.deepEqual(rows.map(r => r.traffic?.tx_bytes), ['5', '5'])
  assert.deepEqual(usageRows(snapshot, now + 30000).map(r => r.traffic), [undefined, undefined])
  for (const bad of [{ purpose: 'business' }, { directions: 2 }, { measured: 2 }, { measured: -1 }]) {
    const s = source(false)
    Object.assign(s.usage[0], bad)
    assert.deepEqual(usageRows({ ...snapshot, sources: [s] }, now), [])
  }
})
test('coincident measurements require the same endpoints, coverage and exact byte and packet sums', () => {
  const interval = { method:'icmp', received:0, timed_out:1, first:iso(-1), last:iso(-1) }
  const measured = () => {
    const s = source(true)
    s.links[0].quality = { traffic: { ...traffic },
      probes: { ...interval, sent:1, excluded:0, loss_percent:100, paths:[], limited:false },
      interval_probes: interval }
    return s
  }
  const check = s => usageRows({ ...snapshot, sources:[s] }, now)[0]
  const unchanged = measured()
  const count = { method:'icmp', received:0, timed_out:1 }
  assert.deepEqual(check(unchanged).interval, count)
  assert.deepEqual(check(unchanged).traffic, traffic)
  assert.equal(usageRows({ ...snapshot, sources:[unchanged] }, now+30000)[0].interval, undefined)
  const remote = source(false)
  remote.links[0].quality = unchanged.links[0].quality
  assert.deepEqual(usageRows({ ...snapshot, sources:[unchanged,remote] }, now).map(r=>r.interval), [count, undefined])
  for (const patch of [{ start:iso(-29999) }, {covered_ms:29999}, {tx_bytes:'6'}, {rx_packets:'2'}]) {
    const s = measured()
    s.usage[0].traffic = { ...traffic, ...patch }
    assert.equal(check(s).interval, undefined)
  }
  const s = measured()
  s.usage[0].directions++
  s.links.push({ ...s.links[0], target:'other', quality:undefined })
  assert.deepEqual(check(s).interval, count)
  s.links[1].target = 'peer'
  assert.equal(check(s).interval, undefined)
  s.links[1].target = 'other'
  s.usage[0].measured++
  assert.equal(check(s).interval, undefined)
})
test('no host HTTP usage, invalid payload, or stale report estimate', () => {
  assert.deepEqual(uploadRows(snapshot, now).map(r => r.bytes), ['104'])
  assert.deepEqual(uploadRows(snapshot, now + 300000), [])
  const s = source(false)
  s.reports = { ...reports, bytes: '18446744073709551616' }
  assert.deepEqual(uploadRows({ ...snapshot, sources: [s] }, now), [])
})
