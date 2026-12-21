import assert from 'node:assert/strict'
import test from 'node:test'
import { expirations, filterNetwork, networkURL, projectNetwork } from '../src/network.ts'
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
