import assert from 'node:assert/strict'
import test from 'node:test'
import { activeGrant, joinCommand, replacementFor } from '../src/collectors.ts'
import { caches, deliveryEvidence, filterNodes, project, sourceState } from '../src/model.ts'
import { sourceRoute } from '../src/api.ts'
import { sourceLink, topologyRoute } from '../src/source.ts'

const now = Date.UTC(2026, 11, 1)
const at = ms => new Date(now + ms).toISOString()
const target = { server_ip: '100.64.0.3', server_url: 'http://100.64.0.3:8080', server_node_id: 'server', tailnet_id: 'network' }

test('same-device replacement is tied to an active grant and exact mode, not names or recent samples', () => {
  const id = (mode, letter) => mode + '-' + letter.repeat(32)
  for (const prefix of ['fc', 'lc', 'ec']) {
    const request = { agent_id: id(prefix, 'a'), node_id: 'paired', expires_at: at(60000) }
    const existing = { agent_id: id(prefix, 'b'), node_id: 'paired', registered: false, machine_name: 'lab' }
    const other = { ...existing, agent_id: id(prefix === 'fc' ? 'lc' : 'fc', 'c') }
    const ignored = [other, { ...existing, node_id: 'other' },
      { ...existing, agent_id: request.agent_id }, { ...existing, agent_id: prefix + '-broken' }]
    assert.equal(activeGrant(request, ignored), undefined)
    assert.equal(activeGrant(request, [...ignored, existing]), existing)
    assert.equal(activeGrant({ ...request, node_id: '' }, [existing]), undefined)
    assert.equal(activeGrant({ ...request, agent_id: 'unknown' }, [existing]), undefined)
    assert.equal(activeGrant(request, []), undefined)
  }
})

test('replacement binds to exactly one existing grant with an explicit private capability', () => {
  const item = { node_id: 'same-device', agent_id: 'fc-' + '1'.repeat(32) }
  const old = { ...item, agent_id: 'fc-' + '2'.repeat(32) }
  const other = { ...old, agent_id: 'lc-' + '3'.repeat(32) }
  const roster = { can_replace: true, sources: [other, old] }
  assert.deepEqual(replacementFor(item, roster), { node_id: item.node_id, previous_agent_id: old.agent_id })
  for (const overrides of [
    { can_replace: false }, { can_replace: undefined }, { can_replace: 'yes' },
    { target: { server_node_id: item.node_id } },
    { sources: [other, { ...old, agent_id: '../invalid' }] }, { sources: [{ ...old, local: true }] },
    { sources: [{ ...old, node_id: 'other-device' }] }, { sources: [item] },
    { sources: [old, { ...old, agent_id: 'fc-' + '4'.repeat(32) }] },
  ]) assert.equal(replacementFor(item, { ...roster, ...overrides }), undefined)
})

test('pairing IDs are ordinary Lite grants, never aliases for another mode or node', () => {
  const item = { node_id: 'same', agent_id: 'lc-' + '2'.repeat(32) }
  const old = { node_id: 'same', agent_id: 'paired.A', instance_id: 'first', registered: true, primary: true }
  const full = { ...old, agent_id: 'fc-' + '4'.repeat(32) }
  const roster = { can_replace: true, sources: [full, old] }
  assert.deepEqual(replacementFor(item, roster), { node_id: item.node_id, previous_agent_id: old.agent_id })
  assert.equal(replacementFor({ ...item, node_id: 'other' }, roster), undefined)
  assert.equal(replacementFor(item, { ...roster, sources: [...roster.sources, { ...old, agent_id: 'extra' }] }), undefined)
  assert.equal(replacementFor(item, { ...roster, sources: [full] }), undefined)
  assert.equal(sourceRoute(old.agent_id, 'receipts'), 'collectors/paired.A/receipts')
  for (const id of ['paired.A', 'node', 'primary', item.agent_id]) {
    assert.deepEqual(topologyRoute(sourceLink(id, 'node-b')), { agent: id, peer: 'node-b', node: '' })
  }
  assert.equal(topologyRoute('#topology/primary/node-b').node, 'node-b')
  for (const id of ['.', '..', 'a/b', 'a?b', '%2e', 'a#b', 'x'.repeat(129)]) {
    assert.throws(() => sourceRoute(id, 'snapshot'))
    assert.equal(topologyRoute('#topology/source/' + id + '/node-b'), null)
  }
})

test('collector queue evidence has a distinct receipt time and no invented live backlog', () => {
  const s = { registered: true, sampled_at: at(-3600000), reporting_until: at(90000), fresh_until: at(-3550000) }
  assert.equal(deliveryEvidence(s, now), undefined)
  const reported = { received_at: at(0), cache: 'degraded_dropped', clock_warning: true, event_gap: true }
  const queue = { pending: 0, discarded: 4294967295, sample_failures: 3 }
  const source = { ...s, delivery: { ...reported, queue } }
  const d = deliveryEvidence(source, now)
  assert.deepEqual(d.queue, queue)
  assert.deepEqual([d.sample, d.received, d.delayed, d.stale], [at(-3600000), at(0), true, false])
  assert.ok(d.clockWarning && d.eventGap)
  assert.equal(d.cache, '可能有缺口')
  assert.equal(caches.degraded_dropped, d.cache)
  const old = deliveryEvidence(source, now + 90000)
  assert.ok(old.stale && !old.delayed)
  assert.equal(old.received, d.received)
  for (const invalid of [null, undefined, 'not-a-time', 123, {}]) {
    assert.equal(deliveryEvidence({ ...s, delivery: { received_at: invalid, queue } }, now), undefined)
  }
  assert.equal(deliveryEvidence({ ...source, registered: false }, now), undefined)
  const unknown = deliveryEvidence({ ...source, sampled_at: null, delivery: { ...reported, cache: '__proto__', event_gap: 'false' } }, now)
  assert.deepEqual([unknown.sample, unknown.cache, unknown.eventGap, unknown.queue], [null, '未上报', false, undefined])
  for (const key of Object.keys(queue)) {
    for (const n of [null, undefined, '0', NaN, true, -1, 1.1, 4294967296]) {
      const malformed = { ...reported, queue: { ...queue, [key]: n } }
      assert.equal(deliveryEvidence({ ...s, delivery: malformed }, now).queue, undefined)
    }
  }
})

test('receiver changes export one explicit step at a time for the original account', () => {
  for (const win of [false, true]) for (const full of [false, true]) {
    for (const step of ['stage', 'apply', 'rollback']) {
      const value = joinCommand(target, win, full, step)
      assert.ok(value.includes((full ? 'full' : 'lite') + '-rebind '))
      assert.ok(value.endsWith(step === 'stage' ? ' stage 100.64.0.3 server network' : ' ' + step))
      assert.doesNotMatch(value, /[;&\r\n]|-run\b|-join\b/)
      assert.equal(joinCommand({ ...target, tailnet_id: 'name;echo' }, win, full, step), '')
    }
  }
  assert.equal(joinCommand(target, true, true, 'other'), '')
})

test('export contains only canonical non-secret routing parameters', () => {
  assert.match(joinCommand(target, true), /observer-lite\.exe lite-join .*100\.64\.0\.3 server network/)
  assert.match(joinCommand(target, false), /observer-server lite-join .* && .*lite-run/)
  assert.match(joinCommand({ ...target, server_url: 'https://private.example.test:8080', server_ip: 'fd7a:115c:a1e0::2' }, false),
    /fd7a:115c:a1e0::2 server network --https private.example.test/)
  for (const change of [
    { server_node_id: 'other\nrun' }, { tailnet_id: '$(anything)' }, { server_ip: '100.64.0.3;' },
    { server_url: 'https://safe.example.test:8080/other' }, { server_url: 'http://external.example.test:8080' },
    { server_ip: '100.128.1.2', server_url: 'http://100.128.1.2:8080' },
    { server_ip: '100.64.299.3' }, { server_ip: '127.0.0.1' }, { server_url: 'https://wrong.ts.net:8080' },
    { server_url: 'https://other@private.example.test:8080' }, { server_url: 'https://domain.test:8080?a=b' },
  ]) assert.equal(joinCommand({ ...target, ...change }, true), '')
  assert.equal(joinCommand(undefined, false), '')
})

test('collector time separates late samples from clock skew and ages only the remaining interval', () => {
  const source = { registered: true, sampled_at: at(-7200000), reporting_until: at(90000), fresh_until: at(-7140000) }
  const clock = { measured_at: at(-30000), evaluated_at: at(0), until: at(60000),
    clock_offset_ms: -2500, clock_uncertainty_ms: 14 }
  const delivery = { received_at: at(0), delivery_delay_ms: 7200000, clock }
  const s = { ...source, delivery }
  const d = deliveryEvidence(s, now)
  assert.equal(d.delayMS, 7200000)
  assert.ok(d.delayed && !d.clockWarning)
  assert.deepEqual(d.clock, { measuredAt: at(-30000), offset: -2500, uncertainty: 14 })
  assert.equal(deliveryEvidence(s, now + 50000).clock.uncertainty, 19)
  assert.equal(deliveryEvidence(s, now + 60000).clock, undefined)
  const old = deliveryEvidence(s, now + 90000)
  assert.ok(old.stale && old.delayMS === 7200000 && !old.clock)
  assert.equal(deliveryEvidence({ ...s, reporting_until: at(-1) }, now).clock, undefined)
  const subms = { ...s, sampled_at: at(1), delivery: { ...delivery, delivery_delay_ms: -0.06 } }
  assert.equal(deliveryEvidence(subms, now).delayMS, -0.06)
  for (const ms of [0, -2321, 3124.45]) {
    const sample = { ...s, sampled_at: at(-ms), delivery: { ...delivery, delivery_delay_ms: ms, clock: { ...clock, clock_offset_ms: 0 } } }
    assert.equal(deliveryEvidence(sample, now).delayMS, ms)
    assert.equal(deliveryEvidence(sample, now).clock.offset, 0)
  }
  const checkClock = (change, age = 0) => deliveryEvidence({ ...s, delivery: { ...delivery, clock: { ...clock, ...change } } }, now + age)
  assert.equal(checkClock({ clock_offset_ms: 30000 }).clockWarning, false)
  assert.equal(checkClock({ clock_offset_ms: -30000.01 }).clockWarning, true)
  assert.equal(checkClock({ clock_uncertainty_ms: 5000 }).clockWarning, false)
  assert.equal(checkClock({ clock_uncertainty_ms: 5000 }, 1000).clockWarning, true)
  for (const values of [{ measured_at: '1970' }, { measured_at: '2026-11-31T23:59:30Z' }, { measured_at: at(1), until: at(90001) },
    { evaluated_at: at(-1) }, { evaluated_at: at(1) }, { evaluated_at: '' }, { until: at(60001) },
    { clock_offset_ms: NaN }, { clock_offset_ms: null }, { clock_offset_ms: '2' }, { clock_offset_ms: 1e99 },
    { clock_uncertainty_ms: -1 }, { clock_uncertainty_ms: 0 }, { clock_uncertainty_ms: 30011 }, { clock_uncertainty_ms: undefined }]) {
    assert.equal(checkClock(values).clock, undefined)
  }
  for (const lag of [null, undefined, '7200000', NaN, 7000000, Infinity]) {
    const item = deliveryEvidence({ ...s, delivery: { ...delivery, delivery_delay_ms: lag } }, now)
    assert.equal(item.delayMS, undefined)
    assert.equal(item.clock.offset, -2500)
  }
  const empty = deliveryEvidence({ ...s, sampled_at: null }, now)
  assert.deepEqual([empty.delayMS, empty.clock], [undefined, undefined])
})

function fixture() {
  const source = { node_id: 'a', agent_id: 'first', machine_name: 'same-name', registered: true,
    sampled_at: at(0), fresh_until: at(60000), reporting_until: at(90000), received_at: at(0), ips: [] }
  const second = { ...source, node_id: 'b', agent_id: 'lc-' + '1'.repeat(32), fresh_until: at(30000) }
  const edge = { target: 'b', activity: 'active', path: 'direct_ipv4', observed_at: at(-1000), path_until: at(50000),
    confidence: 'medium', source: 'observed', ips: [], machine_name: 'same-name' }
  edge.reverse = { ...edge, target: 'a', path: 'peer_relay', evidence: 'observed', path_until: at(20000) }
  return { server_time: at(0), collector: source, links: [edge, { ...edge, target: 'unmanaged' }],
    roster: { sources: [source, second], pending: [{ node_id: 'new', expires_at: at(45000) }] } }
}

test('match by stable node, not label, and expire both directions independently', () => {
  const data = fixture()
  const v = project(data, now)
  assert.equal(v.covered, 2)
  assert.equal(v.managed, 2)
  assert.equal(v.pending.length, 1)
  assert.equal(v.links[0].reverse.path, 'peer_relay')
  assert.equal(v.links[1].reverse, undefined)
  assert.deepEqual(filterNodes(v.nodes, '', 'peer', '').map(n => n.id), ['unmanaged'])
  assert.deepEqual(filterNodes(v.nodes, '', 'managed', '').map(n => n.id), ['a', 'b'])
  const later = project(data, now + 20000)
  assert.equal(later.links[0].path, 'direct_ipv4')
  assert.equal(later.links[0].reverse.path, 'unknown')
  assert.equal(later.links[0].reverse.observed_at, null)
  const old = project(data, now + 45000)
  assert.equal(old.covered, 1)
  assert.equal(old.links[0].reverse.activity, 'unknown')
  assert.equal(old.pending.length, 0)
  data.collector.fresh_until = at(-1)
  const onlyReverse = project(data, now)
  assert.equal(onlyReverse.links[0].path, 'unknown')
  assert.equal(onlyReverse.links[0].reverse.path, 'peer_relay')
  assert.equal(onlyReverse.known, 0)
  data.links[0].reverse.target = 'unrelated'
  assert.equal(project(data, now).links[0].reverse, undefined)
  data.roster.sources[1].registered = false
  assert.equal(project(data, now).managed, 1)
})

test('approval, first report, stale sample and stale reporting are distinct', () => {
  const s = fixture().roster.sources[1]
  assert.equal(sourceState({ ...s, registered: false }, now), '等待注册')
  assert.equal(sourceState({ ...s, reporting_until: null }, now), '等待首报')
  assert.equal(sourceState(s, now), '上报正常')
  assert.equal(sourceState(s, now + 30000), '采样已过期')
  assert.equal(sourceState(s, now + 90000), '采集器失联')
  assert.equal(sourceRoute('', 'snapshot'), 'snapshot')
  assert.equal(sourceRoute(s.agent_id, 'links/a/history'), 'collectors/' + s.agent_id + '/links/a/history')
  assert.throws(() => sourceRoute('../first', 'snapshot'))
})
