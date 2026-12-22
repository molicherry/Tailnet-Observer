import assert from 'node:assert/strict'
import test from 'node:test'
import { project } from '../src/model.ts'
import { initialFilters, linkPage } from '../src/links.ts'

const now = Date.UTC(2026, 11, 1)
const iso = millis => new Date(now + millis).toISOString()
const live = { target: 'p1', machine_name: 'studio', ips: ['100.64.0.8'], online: true, activity: 'active',
  path: 'direct_ipv4', source: 'observed', confidence: 'medium', observed_at: iso(-30000), path_until: iso(30000) }
const snapshot = {
  server_time: iso(0),
  collector: { hostname: 'desktop', node_id: 'self', sampled_at: iso(0), received_at: iso(0),
    fresh_until: iso(60000), reporting_until: iso(90000), ips: [] },
  links: [
    { ...live, target: 'monitor', observer_server: true },
    { ...live, target: 'p2', ips: [], source: 'unknown', path: 'unknown' },
    live,
    { ...live, target: 'idle', ips: [], machine_name: 'laptop', activity: 'idle' },
    { ...live, target: 'away', ips: [], online: false, activity: 'unknown', key_expired: true },
  ],
}
function show(filters = {}, elapsed = 0, data = snapshot, page = 1) {
  return linkPage(project(data, now + elapsed), { ...initialFilters(), ...filters }, page)
}
const ids = (...args) => show(...args).rows.map(n => n.id)

test('one source, stable identities, monitor outside business even for identical labels', () => {
  const d = show()
  assert.equal(d.scope, 'active')
  assert.equal(d.monitor.id, 'monitor')
  assert.deepEqual(d.counts, { all: 4, active: 2, idle: 1, unknown: 1 })
  assert.deepEqual(ids(), ['p1', 'p2'])
  assert.deepEqual(ids({ query: 'STUDIO' }), ['p1', 'p2', 'away'])
  assert.deepEqual(ids({ query: 'STUDIO', scope: 'active' }), ['p1', 'p2'])
  assert.deepEqual(ids({ query: 'laptop' }), ['idle'])
  assert.deepEqual(ids({ query: '100.64.0.8' }), ['p1'])
  assert.deepEqual(ids({ query: 'P2' }), ['p2'])
  assert.deepEqual(ids({ query: 'monitor', scope: 'all' }), [])
  assert.deepEqual(ids({ status: 'expired' }), ['away'])
  assert.deepEqual(ids({ status: 'online', scope: 'idle' }), ['idle'])
  assert.deepEqual(ids({ status: 'offline', scope: 'unknown' }), ['away'])
})

test('filter path evidence separately from activity and age both against the server clock', () => {
  assert.deepEqual(ids({ path: 'known', recent: true }), ['p1'])
  assert.deepEqual(ids({ path: 'direct_ipv4', recent: true }, 1), [])
  assert.deepEqual(ids({ path: 'direct_ipv4' }, 29999), ['p1'])
  assert.deepEqual(ids({ path: 'known' }, 30000), [])
  assert.deepEqual(ids({ scope: 'all', path: 'unknown' }), ['p2'])
  assert.deepEqual(ids({ scope: 'all', path: 'unknown' }, 30000), ['p1', 'p2'])
  assert.deepEqual(ids({ scope: 'idle', path: 'unknown' }), [])
  assert.deepEqual(ids({ path: 'unknown' }, 60000), [])
  const stale = show({}, 60000)
  assert.equal(stale.scope, 'all')
  assert.equal(stale.counts.unknown, 4)
  assert.equal(stale.monitor.link.path, 'unknown')
  assert.ok(stale.rows.every(n => !n.keyExpired && n.connection === 'unknown' && !n.link.observed_at))
  assert.deepEqual(ids({ recent: true }, 0, { ...snapshot, links: [{ ...live, observed_at: iso(1) }] }), [])
})

test('page boundaries stay bounded after refresh or no registration', () => {
  const large = { ...snapshot, links: Array.from({ length: 1001 }, (_, i) => ({ ...live, target: 'p' + (1001 - i) })) }
  const last = show({}, 0, large, 999)
  assert.equal(last.pages, 167)
  assert.equal(last.index, 167)
  assert.equal(last.total, 1001)
  assert.equal(last.offset, 996)
  assert.deepEqual(last.rows.map(n => n.id), ['p997', 'p998', 'p999', 'p1000', 'p1001'])
  assert.equal(show({}, 0, large, -1).rows.length, 6)
  assert.equal(show({}, 0, snapshot, last.index).index, 1)
  const empty = show({}, 0, { server_time: iso(0), collector: null, links: [] }, 3)
  assert.equal(empty.index, 1)
  assert.equal(empty.total, 0)
  assert.equal(empty.monitor, undefined)
  assert.deepEqual(empty.rows, [])
})
