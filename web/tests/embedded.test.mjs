import { test } from 'node:test'
import assert from 'node:assert/strict'
import { modeName, project } from '../src/model.ts'
import { sourceRoute } from '../src/api.ts'

const id = 'ec-' + 'a'.repeat(32)
const at = ms => new Date(ms).toISOString()
const underlay = { total_dials: 9, failed_dials: 2, sampled_at: at(0) }
const c = { node_id: 'source', agent_id: id, mode: 'agent-embedded', registered: true,
  ips: [], sampled_at: at(0), fresh_until: at(10000), underlay }

test('Embedded identity and fresh aggregate only, with the core path legend', () => {
  assert.equal(modeName({ agent_id: id }), 'Embedded')
  assert.equal(sourceRoute(id, 'snapshot'), 'collectors/' + id + '/snapshot')
  assert.throws(() => sourceRoute(id + '/reader', 'snapshot'))
  const view = (collector, now = 1000) => project({ collector, links: [] }, now)
  assert.deepEqual(view(c).underlay, underlay)
  assert.equal(view(c).groups.some(g => g.key === 'derp'), true)
  assert.equal(view(c, 10000).underlay, undefined)
  for (const bad of [{ failed_dials: -1 }, { total_dials: 1 }, { sampled_at: at(-1) }, { total_dials: 2 ** 54 }]) {
    assert.equal(view({ ...c, underlay: { ...underlay, ...bad } }).underlay, undefined)
  }
  assert.equal(view({ ...c, agent_id: 'fc-' + 'f'.repeat(32), mode: 'agent-full' }).underlay, undefined)
})

test('an Embedded reverse observation never borrows another core collector freshness', () => {
  const other = { ...c, node_id: 'other', fresh_until: at(4000) }
  const full = { ...other, agent_id: 'fc-' + 'f'.repeat(32), mode: 'agent-full', fresh_until: at(9000) }
  const reverse = { core: true, mode: 'agent-embedded', target: c.node_id, activity: 'active', path: 'derp',
    confidence: 'high', evidence: 'observed', path_until: at(9000) }
  const snapshot = { collector: { ...c, agent_id: 'ec-' + 'b'.repeat(32) },
    links: [{ target: 'other', ips: [], activity: 'idle', reverse }], roster: { sources: [full, other] } }
  assert.equal(project(snapshot, 3000).links[0].reverse.path, 'derp')
  const view = project(snapshot, 5000)
  assert.equal(view.nodes[1].source.agent_id, id)
  assert.equal(view.nodes[1].sourceFresh, false)
  assert.equal(view.links[0].reverse.path, 'unknown')
})
