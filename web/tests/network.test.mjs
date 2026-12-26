import assert from 'node:assert/strict'
import test from 'node:test'
import { edgePath, expirations, filterNetwork, networkURL, projectNetwork, vertexRole } from '../src/network.ts'
import { clientVersion, pathTitle } from '../src/model.ts'
import { networkOverview } from '../src/networkOverview.ts'
import { layout } from '../src/networkLayout.ts'

const now = Date.UTC(2026, 4, 1)
const iso = delta => new Date(now + delta).toISOString()
const link = (target, path = 'direct_ipv4') => ({
  target, machine_name: target, path, activity: 'active', confidence: 'medium',
  observed_at: iso(-15000), path_until: iso(20000),
})
function source(id, links, mode = 'lite') {
  return { node_id: id, agent_id: mode + id, machine_name: 'same-name', mode: 'agent-' + mode,
    registered: true, primary: id === 'a' && mode === 'lite', fresh_until: iso(50000), sampled_at: iso(-10000), links }
}
const data = { server_time: iso(0), sources: [
  source('a', [link('peer'), { ...link('monitor'), observer_server: true }, { ...link('b'), activity: 'idle' }]),
  source('b', [link('peer'), link('a', 'peer_relay')]),
  { ...source('b', [link('a', 'derp')], 'full'), agent_id: 'fc-' + '1'.repeat(32), fresh_until: iso(10000) },
  { ...source('c', [link('phantom')]), registered: false, fresh_until: null },
] }
test('observed relay belongs to a live Full direction, never another reporter or a stale sample', () => {
  const sources = [source('a', [{ ...link('b','derp'), relay_name: 'lab/3a' }], 'full'),
    source('b', [{ ...link('a','peer_relay'), relay_name:'test-hop' }], 'full'),
    source('a', [{ ...link('b','derp'), relay_name:'unverified' }])]
  const graph = projectNetwork({sources, server_time:iso(0)},now)
  const ab = graph.edges.find(e => e.id === 'a/b'), ba = graph.edges.find(e => e.id === 'b/a')
  assert.match(edgePath(ab), /lab\/3a/)
  assert.doesNotMatch(edgePath(ab), /unverified|test-hop/)
  assert.match(edgePath(ba), /test-hop/)
  assert.doesNotMatch(edgePath(ba), /lab\/3a/)
  const expired = projectNetwork({sources, server_time:iso(0)},now+20000)
  for(const edge of expired.edges) {
    assert.equal(edge.reports.some(r => r.relay_name),false)
    assert.doesNotMatch(edgePath(edge), /lab|test-hop|unverified/)
  }
  assert.equal(pathTitle('derp', 'relay.invalid'), 'DERP · 中继名称未确认')
  assert.equal(pathTitle('direct_ipv4', 'old'), '直连 IPv4')
})
test('the collector list reports the client from its own latest snapshot', () => {
  const sample = {...data.sources[0], client_version:'v1.8.1-rc.2'}
  assert.equal(clientVersion(sample, now), 'v1.8.1-rc.2')
  assert.equal(clientVersion(sample, now+50000), 'v1.8.1-rc.2 · 上次上报')
  assert.equal(clientVersion({...sample,sampled_at:null}, now), '等待首报')
  assert.equal(clientVersion({...sample,client_version:'v1.2.3+user'}, now),'未上报')
  assert.equal(clientVersion(data.sources[0], now),'未上报')
})
test('shared target and multiple reporters are different from a reverse observation', () => {
  const g = projectNetwork(data, now)
  assert.equal(g.fresh, 3)
  assert.equal(g.nodes.length, 5)
  assert.equal(g.nodes.find(n => n.id === 'b').collectors.length, 2)
  assert.equal(g.nodes.filter(n => n.duplicate).length, 3)
  assert.deepEqual(g.edges.map(e => e.id).sort(), ['a/b', 'a/monitor', 'a/peer', 'b/a', 'b/peer'])
  const back = g.edges.find(e => e.id === 'b/a')
  assert.equal(back.different, true)
  assert.equal(back.path, 'unknown')
  assert.equal(back.active, true)
  assert.deepEqual(back.reports.map(r => r.path), ['peer_relay', 'derp'])
  assert.equal(networkURL(back.reports[1].source, 'a'), '#topology/fc-' + '1'.repeat(32) + '/a')
  assert.equal(networkURL(data.sources[0], 'peer'), '#topology/primary/peer')
  assert.equal(g.edges.find(e => e.id === 'a/b').path, 'unknown')
  assert.equal(g.edges.filter(e => e.to.monitor).length, 1)
})
test('a shared host is one real receiver and its mixed traffic is excluded from application totals', () => {
  const receiver = { ...link('host'), observer_server: true, machine_name: 'same-name' }
  const sources = [source('a', [receiver, link('b')]), source('b', [receiver])]
  for (const mode of ['host', 'standalone', undefined]) {
    const graph = projectNetwork({ receiver_mode: mode, server_time: iso(0), sources }, now)
    const nodes = graph.nodes.filter(v => v.monitor)
    assert.equal(nodes.length, 1)
    assert.equal(nodes[0].id, 'host')
    assert.equal(nodes[0].collectors.length, 0)
    assert.equal(vertexRole(nodes[0]), mode === 'host' ? '宿主机兼接收端' : '监控服务')
    assert.deepEqual(graph.edges.filter(e => e.to === nodes[0]).map(e => e.id).sort(), ['a/host', 'b/host'])
    assert.deepEqual(networkOverview(graph, now).active.map(e => e.id), ['a/b'])
  }
})
test('each source and path expires separately during a pause, without inferring idle', () => {
  assert.deepEqual(expirations(data), [now + 50000, now + 20000, now + 10000, now])
  const back = at => projectNetwork(data, now + at).edges.find(e => e.id === 'b/a')
  assert.equal(back(9999).different, true)
  assert.equal(back(10000).different, false)
  assert.equal(back(10000).path, 'peer_relay')
  assert.equal(back(10000).reports[1].observed_at, null)
  assert.equal(back(20000).active, true)
  assert.equal(back(20000).path, 'unknown')
  assert.equal(back(50000).active, false)
  assert.equal(back(50000).reports[0].activity, 'unknown')
  assert.equal(projectNetwork(data, now + 50000).edges.length, 5)
})
test('search finds both sources for an unmanaged peer and does not drop isolated sources by default', () => {
  const g = projectNetwork(data, now)
  assert.deepEqual(filterNetwork(g, ' PEER ', 'all', true).edges.map(e => e.id), ['a/peer', 'b/peer'])
  assert.equal(filterNetwork(g, '', 'all', false).nodes.length, 4)
  assert.equal(filterNetwork(g, '', 'all', true).nodes.length, 5)
  assert.equal(filterNetwork(g, '', 'active', false).edges.length, 3)
  assert.equal(filterNetwork(g, '', 'idle', true).edges.length, 1)
  assert.equal(filterNetwork(g, 'absent', 'all', true).nodes.length, 0)
  assert.deepEqual(projectNetwork({ sources: [] }, now), { nodes: [], edges: [], fresh: 0 })
})
test('diagram contains every direction and separates reciprocal paths at phone and desktop sizes', () => {
  for (const n of [1, 2, 3, 6, 7, 21, 34, 50, 75, 533]) {
    const ids = Array.from({ length: n }, (_, i) => 'node-' + i)
    const sources = ids.slice(0, n > 50 ? 2 : n).map(id => source(id, ids.filter(p => p !== id).map(p => link(p))))
    const g = projectNetwork({ sources }, now)
    for (const narrow of [true, false]) {
      const view = layout(g.nodes, g.edges, narrow)
      assert.equal(view.lines.length, sources.length * (n - 1))
      assert.equal(new Set(view.points.map(p => p.x + '/' + p.y)).size, n)
      assert.ok(view.points.every(p => Math.abs(p.x) + p.radius < view.width / 2 && Math.abs(p.y) + p.radius < view.height / 2))
      const byID = new Map(view.lines.map(l => [l.edge.id, l.d]))
      for (const { edge, d } of view.lines) {
        assert.doesNotMatch(d, /NaN|Infinity/)
        const reverse = byID.get(edge.to.id + '/' + edge.from.id)
        if (reverse) assert.notEqual(d.split(' Q')[1].split(' ').slice(0, 2).join(), reverse.split(' Q')[1].split(' ').slice(0, 2).join())
      }
    }
  }
})

test('overview counts each writer node and each directed business edge once', () => {
  const projections = projectNetwork(data, now)
  const v = networkOverview(projections, now)
  assert.equal(v.sources.length, 4)
  assert.equal(v.covered, 2)
  assert.equal(v.active.length, 3)
  assert.equal(v.business.length, 4)
  assert.equal(v.conflicting, 1)
  assert.equal(v.known, 2)
  assert.deepEqual(v.groups.map(g => g.count), [2, 0, 0, 0, 1])
  const later = networkOverview(projectNetwork(data, now + 10000), now + 10000)
  assert.equal(later.known, 3)
  assert.equal(later.conflicting, 0)
  assert.equal(later.covered, 2)
  const stale = networkOverview(projectNetwork(data, now + 50000), now + 50000)
  assert.equal(stale.available, false)
  assert.equal(stale.covered, 0)
  assert.equal(stale.presence.unknown, 5)
})

test('collector loss, key expiry, device connectivity and missing snapshots stay independent', () => {
  const snapshot = { ...data, sources: [
    { ...source('a', [{ ...link('b'), presence: { online: false, key_expired: true } }]),
      reporting_until: iso(75000), presence: { online: true } },
    { ...source('c', [{ ...link('a'), presence: { online: false } }]), reporting_until: iso(80000) },
  ] }
  assert.ok(expirations(snapshot).includes(now + 75000))
  const overview = at => networkOverview(projectNetwork(snapshot, at), at)
  assert.deepEqual(overview(now).presence, { online: 0, offline: 1, expired: 1, conflict: 1, unknown: 2 })
  assert.equal(overview(now + 74000).silent, 0)
  const stale = overview(now + 75000)
  assert.equal(stale.silent, 1)
  assert.equal(stale.presence.offline, 0)
  assert.equal(stale.presence.expired, 0)
  assert.equal(stale.available, false)
  const pending = networkOverview(projectNetwork({ ...data, sources: [data.sources[3]] }, now), now)
  assert.equal(pending.available, false)
  assert.equal(pending.seen, false)
  assert.equal(pending.silent, 0)
})

test('absence of current business evidence is different from confirmed idle traffic', () => {
  const summarize = links => networkOverview(projectNetwork({ ...data, sources: [source('a', links)] }, now), now)
  assert.equal(summarize([]).available, false)
  assert.equal(summarize([{ ...link('server'), observer_server: true }]).available, false)
  assert.equal(summarize([{ ...link('peer'), activity: 'unknown' }]).available, false)
  const idle = summarize([{ ...link('peer'), activity: 'idle' }])
  assert.equal(idle.available, true)
  assert.equal(idle.active.length, 0)
})
