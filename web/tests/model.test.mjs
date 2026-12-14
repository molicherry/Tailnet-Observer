import assert from 'node:assert/strict'
import test from 'node:test'
import { project, percent, filterNodes, filterStatus, nodeUrl, timeText } from '../src/model.ts'

const now = Date.UTC(2026, 11, 1)
const iso = millis => new Date(now + millis).toISOString()
function sample() {
  const live = { target: 'direct', path: 'direct_ipv4', activity: 'active', source: 'observed',
    confidence: 'medium', path_until: iso(50000), observed_at: iso(-10000), ips: ['100.64.0.8'], observer_server: false }
  return {
    server_time: iso(0),
    collector: { hostname: 'Laptop', node_id: 'self', ips: ['100.64.0.1'], received_at: iso(0),
      sampled_at: iso(0), fresh_until: iso(60000), reporting_until: iso(90000), cache: 'empty' },
    links: [live, { ...live, target: 'srv', observer_server: true, ips: [] },
      { ...live, target: 'unknown', source: 'unknown', path: 'unknown', ips: [] },
      { ...live, target: 'idle', activity: 'idle', ips: [] }],
  }
}
test('business paths exclude monitoring, idle and unknown evidence', () => {
  const v = project(sample(), now)
  assert.equal(v.nodes.length, 5)
  assert.equal(v.active.length, 2)
  assert.equal(percent(v.known, v.active.length), '50%')
  assert.equal(v.preview.length, 3)
  assert.equal(v.links[3].path, 'unknown')
  assert.equal(v.groups.find(g => g.key === 'unknown').count, 1)
  assert.equal(timeText(null), '未观测')
})
test('path and snapshot age independently even when updates have stopped', () => {
  const data = sample()
  assert.equal(project(data, now + 49999).known, 1)
  const oldPath = project(data, now + 50000)
  assert.equal(oldPath.active.length, 2)
  assert.equal(oldPath.known, 0)
  const old = project(data, now + 60000)
  assert.equal(old.stale, true)
  assert.equal(old.reporting, 'healthy')
  assert.equal(old.active.length, 0)
  assert.ok(old.links.every(l => l.activity === 'unknown' && l.path === 'unknown' && !l.observed_at))
  assert.equal(project(data, now + 90000).reporting, 'unavailable')
  assert.equal(data.links[0].path, 'direct_ipv4')
})
test('empty, missing, delayed or idle never invent a path percentage', () => {
  const empty = project({ server_time: iso(0), collector: null, links: [] }, now)
  assert.equal(empty.nodes.length, 0)
  assert.equal(empty.freshness, '缺失')
  assert.equal(percent(empty.known, empty.active.length), '—')
  const data = sample()
  data.links = data.links.slice(-1)
  const idle = project(data, now)
  assert.equal(idle.active.length, 0)
  assert.equal(percent(idle.known, idle.active.length), '—')
  data.collector.cache = 'degraded_dropped'
  data.collector.sampled_at = iso(-7200000)
  data.collector.fresh_until = iso(-7140000)
  const delayed = project(data, now)
  assert.equal(delayed.reporting, 'healthy')
  assert.ok(delayed.stale && delayed.warnings.length === 2)
})
test('filters use node IDs, names, IPs, paths and collector visibility', () => {
  const { nodes } = project(sample(), now)
  assert.equal(filterNodes(nodes, 'LAP', 'all', '')[0].id, 'self')
  assert.deepEqual(filterNodes(nodes, '100.64.', 'peer', 'active').map(n => n.id), ['direct'])
  assert.equal(filterNodes(nodes, '', 'managed', '').length, 1)
  assert.equal(filterNodes(nodes, '', 'all', 'monitor').length, 1)
  assert.equal(filterNodes(nodes, '', 'all', 'idle').length, 1)
  assert.equal(filterNodes(nodes, '', 'all', 'peer_relay').length, 0)
})

test('names can change and collide without changing stable identity, roles, or history URLs', () => {
  const data = sample()
  data.collector.machine_name = 'studio'
  data.links[0].machine_name = 'studio'
  data.links[1].machine_name = 'private-server'
  const v = project(data, now)
  assert.equal(v.collectorName, 'studio')
  assert.deepEqual(filterNodes(v.nodes, 'STUDIO', 'all', '').map(n => n.id), ['self', 'direct'])
  assert.equal(filterNodes(v.nodes, 'laptop', 'all', '')[0].id, 'self')
  assert.equal(filterNodes(v.nodes, 'Observer Server', 'all', '')[0].name, 'private-server')
  assert.equal(filterNodes(v.nodes, 'private-server', 'peer', 'monitor')[0].id, 'srv')
  data.links[0].machine_name = 'studio-2'
  const renamed = project(data, now).preview[0]
  assert.equal(renamed.name, 'studio-2')
  assert.equal(nodeUrl(renamed.id), '#nodes/direct')
  assert.equal(v.nodes.at(-1).name, 'idle')
})

test('the collector stays first and the table sorts by name while preserving ID association', () => {
  const data = sample()
  data.collector.machine_name = 'zulu'
  data.links.forEach((p, i) => { p.machine_name = ['studio-10', 'lab', 'studio-2', 'alpha'][i] })
  const { nodes } = project(data, now)
  assert.deepEqual(filterNodes(nodes, '', 'all', '').map(n => n.id), ['self', 'idle', 'srv', 'unknown', 'direct'])
  assert.equal(nodes[1].id, 'direct')
})

test('connections, key expiry, reporting, and traffic are independent and age safely', () => {
  const data = sample()
  assert.deepEqual(project(data, now).counts, { online: 0, offline: 0, unknown: 5, expired: 0, expiryKnown: 0 })
  data.collector.online = true
  Object.assign(data.links[0], { online: false, machine_name: 'reader', key_expiry: iso(600000) })
  Object.assign(data.links[1], { online: true, key_expiry: 'invalid' })
  Object.assign(data.links[2], { online: false, key_expired: true, key_expiry: iso(-120000) })
  Object.assign(data.links[3], { online: true })
  const v = project(data, now + 59999)
  assert.deepEqual(v.counts, { online: 3, offline: 2, unknown: 0, expired: 1, expiryKnown: 2 })
  assert.equal(v.nodes[2].keyExpiry, null)
  assert.equal(v.nodes[1].keyExpiry, iso(600000))
  assert.equal(v.nodes[3].keyExpired, true)
  assert.equal(v.reporting, 'healthy')
  assert.equal(filterStatus(filterNodes(v.nodes, '', 'peer', 'idle'), 'online', false)[0].id, 'idle')
  assert.deepEqual(filterStatus(v.nodes, 'offline', true).map(n => n.id), ['unknown'])
  assert.equal(filterStatus(v.nodes, 'online', true).length, 0)
  assert.equal(filterStatus(v.nodes, '', true).length, 1)
  const stale = project(data, now + 60000)
  assert.deepEqual(stale.counts, { online: 0, offline: 0, unknown: 5, expired: 0, expiryKnown: 0 })
  assert.equal(stale.nodes[1].name, 'reader')
  assert.ok(stale.nodes.every(n => !n.keyExpired && !n.keyExpiry))
  assert.equal(filterStatus(stale.nodes, 'unknown', false).length, 5)
  assert.equal(data.links[0].online, false)
})
