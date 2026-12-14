import assert from 'node:assert/strict'
import test from 'node:test'
import { project, percent, filterNodes, timeText } from '../src/model.ts'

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
