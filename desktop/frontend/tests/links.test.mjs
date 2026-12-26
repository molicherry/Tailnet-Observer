import { test } from 'node:test'
import assert from 'node:assert/strict'
import { echoView, connectionView, intervalSummary, moving, rate, bytes, machineLabel, recentLinkEvents } from '../src/links.ts'
import { controlView, responseText, summarize } from '../src/model.ts'

function report() {
  return {
    at: '2026-12-01T00:01:00Z',
    network: { state: 'Running', peers: 2, active: 1, expired: 1, paths: { direct4: 0, direct6: 0, unknown: 0, peerRelay: 0, derp: 1 } },
    service: { state: 'running', location: 'companion' },
    platform: { windows_10_11_x64_target: true, native_arch: 'amd64', binary_arch: 'amd64', wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
    controls: { actions: ['disconnect', 'logout', 'account-switch', 'file-send', 'file-receive', 'drive-list', 'drive-start', 'drive-unshare', 'drive-share'],
      revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', dns: false, routes: true, usingExit: false, advertising: false, unattended: true },
    connections: { measured: true, seconds: 30, rows: [
      { slot: 'AAAAAAAAAAAAAAAA', name: 'laptop', active: true, online: true, path: 'derp', bytes: { sent: 300, received: 20 }, delta: { sent: 200, received: 0 },
        transfers: [{ path: 'direct_ipv4', bytes: { sent: 200, received: 0 } }], handshake: '2026-12-01T00:00:58Z' },
    ] },
  }
}

test('relay names must belong to the given route and timeline segment', () => {
  const data = report()
  const row = data.connections.rows[0]
  row.relayName = 'lab/1b'
  const minute = { ago: 0, at: data.at, states: ['derp', 'derp'], relays:['lab/1a','lab/1b'], switches: 0 }
  row.timeline = [minute]
  assert.equal(connectionView(data,true).rows[0].relayName,'lab/1b')
  for (const relays of [['lab/1b'],['lab/1b','lab/1b'],['lab/1a','lab/other'],['wrong.name','lab/1b']]) {
    row.timeline = [{...minute,relays}]
    assert.ok(!connectionView(data,true))
  }
  delete row.timeline
  for (const label of ['lab/tskey-hidden','a/b/c','one.invalid','10.0.0.1','1:2',null,5]) {
    row.relayName = label
    assert.ok(!connectionView(data,true))
  }
  row.path = 'direct_ipv4'
  row.relayName = 'old'
  assert.ok(!connectionView(data,true))
})

test('live passive quality requires continuous local evidence but no probe or upload', () => {
  const v = report()
  const row = v.connections.rows[0]
  const passive = { intervals: 1, positions: 99, missing: 0, loss_percent: 0, paths: [], limited: false }
  row.passive = passive
  assert.deepEqual(connectionView(v, true).rows[0].passive, passive)
  v.connections.seconds = 60
  assert.ok(!connectionView(v, true))
  v.connections.seconds = 30
  row.passive = { ...passive, positions: 0 }
  assert.ok(!connectionView(v, true))
  row.passive = passive
  delete row.delta
  assert.ok(!connectionView(v, true))
})

test('recent path evidence is scoped to this frame, exact slot, transitions and nanoseconds', () => {
  const view = report()
  const first = view.connections.rows[0]
  const sample = { at: '2026-12-01T00:00:58Z', from: 'direct_ipv4', to: 'derp' }
  const second = { ...first, slot: 'BBBBBBBBBBBBBBBB', changes: [sample, { ...sample, at: '2026-12-01T00:00:58.000000001Z', from: 'derp', to: 'direct_ipv6', direct: 'restored' }] }
  first.changes = [sample, { ...sample, at: '2026-12-01T00:00:58.000Z' },
    { ...sample, at: '2026-11-30T23:46:00Z', to: 'direct_ipv6' }]
  const items = [first, second].map(row => ({ row, label: row.name }))
  const events = recentLinkEvents(items, view.at)
  assert.deepEqual(events.map(e => [e.slot, e.repeats, e.kind]), [
    [second.slot, 1, 'path.recovered'], [first.slot, 2, 'path.degraded'], [second.slot, 1, 'path.degraded'], [first.slot, 1, 'path.changed'],
  ])
  assert.deepEqual(recentLinkEvents([], view.at), [])
  assert.deepEqual(recentLinkEvents(items, 'bad-time'), [])
  assert.equal(recentLinkEvents(items, '2026-12-01T00:01:00.000000001Z').length, 3)
  assert.equal(recentLinkEvents(items, sample.at).length, 3)
  for (const patch of [{ from: 'unknown' }, { to: 'direct_ipv4' }, { to: 'unverified' },
    { at: '2026-11-31T23:59:10Z' }, { at: '2026-12-01T00:01:00.000000001Z' }]) {
    first.changes = [{ ...sample, ...patch }]
    assert.deepEqual(recentLinkEvents(items.slice(0, 1), view.at), [])
  }
})

test('only a verified first selection or prior direct path qualifies a relay transition', () => {
  const v = report()
  const row = v.connections.rows[0]
  const at = '2026-12-01T00:00:58Z'
  for (const [from, to, direct, kind] of [
    ['unknown', 'direct_ipv6', 'first', 'path.first'],
    ['derp', 'direct_ipv4', 'first', 'path.first'],
    ['peer_relay', 'direct_ipv4', 'restored', 'path.recovered'],
    ['derp', 'direct_ipv6', undefined, 'path.direct'],
    ['direct_ipv6', 'direct_ipv4', undefined, 'path.changed'],
    ['unknown', 'direct_ipv4', undefined], ['unknown', 'derp', 'first'],
    ['unknown', 'direct_ipv4', 'restored'], ['direct_ipv6', 'direct_ipv4', 'first'],
    ['direct_ipv6', 'derp', 'restored'], ['derp', 'direct_ipv4', 'invalid'],
  ]) {
    row.changes = [{ at, from, to, direct }]
    assert.equal(!!connectionView(v, true), Boolean(kind))
    const events = recentLinkEvents([{ row, label: row.name }], v.at)
    assert.deepEqual(events.map(e => e.kind), kind ? [kind] : [])
  }
})

test('native path minutes require bounded, chronological evidence for the current row', () => {
  const v = report()
  const row = v.connections.rows[0]
  row.changes = [{ at: '2026-12-01T00:00:57Z', from: 'direct_ipv4', to: 'derp' }]
  const current = { ago: 0, at: v.at, states: ['direct_ipv4', 'derp'], switches: 1 }
  const older = { ago: 1, at: '2026-12-01T00:00:00Z', states: ['direct_ipv4'], switches: 0 }
  row.timeline = [current, older]
  row.presence = [{ at: v.at, online: true }]
  assert.equal(connectionView(v, true), v.connections)
  for (const patch of [
    { timeline: undefined }, { timeline: [] }, { timeline: [null] }, { timeline: [older, current] },
    { timeline: [current, older, older] }, { timeline: [current, { ...older, ago: 2 }] },
    { timeline: [current, { ...older, ago: 14, at: '2026-11-30T23:45:59.999999999Z' }] },
    { timeline: [{ ...current, states: ['derp'] }] }, { timeline: [{ ...current, states: ['derp', 'offline'] }] },
    { timeline: [{ ...current, states: ['unknown', 'invalid', 'derp'] }] },
    { timeline: [{ ...current, states: ['derp', 'derp'] }] },
    { timeline: [{ ...current, states: Array(5).fill(['direct_ipv4', 'derp']).flat() }] },
    { timeline: [{ ...current, switches: 101 }] }, { timeline: [{ ...current, truncated: true }] },
    { changes: undefined }, { presence: Array(13).fill(row.presence[0]) },
    { presence: [{ at: '2026-12-01T00:01:00.000000001Z', online: true }] },
    { presence: [{ at: v.at, online: 'yes' }] },
  ]) {
    const invalid = structuredClone(v)
    Object.assign(invalid.connections.rows[0], patch)
    assert.equal(connectionView(invalid, true), undefined)
  }
})

test('local label requires a verified session and a safe short name', () => {
  const base = { ...report(), localName: 'lab-desktop' }
  assert.equal(machineLabel(base, true), 'lab-desktop')
  assert.equal(machineLabel(base, false), '本机')
  for (const localName of [undefined, null, 5, '', 'host.example.invalid', 'private user', 'host-tskey-example', 'a'.repeat(64)]) {
    assert.equal(machineLabel({ ...base, localName }, true), '本机')
  }
  for (const state of ['NeedsLogin', 'Starting', 'NoState', 'NeedsMachineAuth', 'unknown']) {
    assert.equal(machineLabel({ ...base, network: { ...base.network, state } }, true), '本机')
  }
})

test('only the authenticated view can display labels and current paths with comparable traffic samples', () => {
  const state = report()
  assert.equal(connectionView(state, false), undefined)
  assert.deepEqual(connectionView(state, true), state.connections)
  assert.deepEqual(summarize(state).paths, [0, 0, 0, 0, 1])
  for (const edit of [
    r => { r.name = 'name.example.invalid' }, r => { r.name = 'n\u202eext' }, r => { r.name = '192.0.2.1' },
    r => { r.slot = 'invalid' }, r => { delete r.slot }, r => { r.active = false }, r => { r.path = 'via-derp' }, r => { r.handshake = '2026-12-01T00:01:01Z' },
    r => { r.delta.sent++ }, r => { r.bytes.received = Number.MAX_SAFE_INTEGER + 1 }, r => { r.bytes.sent = -1 },
    r => { r.transfers[0].path = 'unknown' }, r => { r.transfers[0].bytes.received = 1 },
    r => { r.transfers.push(r.transfers[0]) }, r => { delete r.delta }, r => { delete r.bytes },
  ]) {
    const v = report()
    edit(v.connections.rows[0])
    assert.equal(connectionView(v, true), undefined)
  }
  for (const bad of [0, 0.6, 76, Infinity, '30', NaN, undefined]) {
    const state = report()
    state.connections.seconds = bad
    assert.equal(connectionView(state, true), undefined)
  }
  const v = report()
  v.connections.measured = false
  assert.equal(connectionView(v, true), undefined)
  v.network.paths.derp++
  assert.equal(summarize(v).paths, null)
  assert.equal(bytes(0), '0 B')
  assert.equal(bytes(1024), '1 KiB')
  assert.equal(rate(1, 30), '<1 B/s')
  assert.equal(rate(0, 30), '0 B/s')
  assert.equal(rate(undefined, 30), '—')
  assert.equal(rate(99), '—')
})

test('local interval uses comparable deltas once, preserves direction and distinguishes silence from gaps', () => {
  const v = report().connections
  const first = v.rows[0]
  first.packets = { sent: 3, received: 0 }
  const peer = { ...first, slot: 'BBBBBBBBBBBBBBBB', bytes: { sent: 8000, received: 9000 },
    delta: { sent: 0, received: 444 }, packets: { sent: 0, received: 7 } }
  v.rows.push(peer, { slot: 'CCCCCCCCCCCCCCCC', name: 'unmeasured' })
  assert.deepEqual(intervalSummary(v), { peers: 2, bytes: { sent: 200, received: 444 }, packets: { sent: 3, received: 7 } })
  delete peer.packets
  assert.deepEqual(intervalSummary(v), { peers: 2, bytes: { sent: 200, received: 444 }, packets: undefined })
  const idle = { ...first, delta: { sent: 0, received: 0 }, packets: { sent: 0, received: 0 } }
  v.rows = [idle]
  assert.equal(moving(idle), false)
  assert.deepEqual(intervalSummary(v), { peers: 1, bytes: idle.delta, packets: idle.packets })
  idle.packets.sent++
  assert.equal(moving(idle), true)
  assert.equal(intervalSummary({ ...v, seconds: undefined }), undefined)
  assert.equal(intervalSummary({ ...v, measured: false }), undefined)
  assert.equal(intervalSummary({ ...v, rows: [{ bytes: first.bytes }] }), undefined)
})

test('local interval accounts for non-displayed peers without unsafe totals or fake coverage', () => {
  const state = report()
  const v = state.connections
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  const first = v.rows[0]
  v.rows = Array.from({ length: 128 }, (_, i) => ({
    ...first, active: false, path: 'unknown', packets: { sent: 2, received: 0 },
    slot: 'Q'.repeat(14) + alphabet[i >> 5] + alphabet[i % 32],
  }))
  state.network.peers = 132
  v.more = 3
  assert.equal(intervalSummary(v), undefined)
  v.unlisted = { peers: 2, bytes: { sent: 40, received: 3 }, packets: { sent: 1, received: 3 } }
  assert.deepEqual(intervalSummary(connectionView(state, true)), {
    peers: 130, bytes: { sent: 25640, received: 3 }, packets: { sent: 257, received: 3 },
  })
  for (const bad of [null, { peers: -1 }, { peers: 4 }, { peers: 1.1 }, { peers: 0, bytes: first.bytes },
    { peers: 1, packets: { sent: -1, received: 2 } }, { peers: 2, bytes: { sent: Number.MAX_SAFE_INTEGER + 1, received: 3 } }]) {
    assert.equal(connectionView({ ...state, connections: { ...v, unlisted: bad } }, true), undefined)
  }
  v.unlisted.bytes.sent = Number.MAX_SAFE_INTEGER
  const overflow = intervalSummary(v)
  assert.equal(overflow.bytes, undefined)
  assert.equal(overflow.packets.sent, 257)
  delete v.unlisted.packets
  assert.equal(intervalSummary(v).packets, undefined)
  v.unlisted = { peers: 0 }
  assert.equal(intervalSummary(v).peers, 128)
  assert.equal(intervalSummary(v).bytes.sent, 25600)
})

test('tool actions are a closed set, disabled on partial or inconsistent capabilities', () => {
  const v = report()
  const c = controlView(v)
  assert.ok(c.accounts && c.files && c.drive)
  for (const action of ['logout', 'account-switch', 'file-receive', 'drive-list', 'drive-start', 'drive-unshare']) {
    const v = report()
    v.controls.actions = v.controls.actions.filter(a => a !== action)
    assert.equal(controlView(v), undefined)
  }
  for (const action of ['profile-login', 'file-send', 'drive-stop', 'drive-all']) {
    const v = report()
    v.controls.actions.push(action)
    assert.equal(controlView(v), undefined)
  }
  v.controls.sharing = 2
  assert.equal(controlView(v), undefined)
  v.controls.actions.push('drive-stop')
  assert.equal(controlView(v).sharing, 2)
  v.network.state = 'Stopped'
  v.controls.actions[0] = 'connect'
  assert.equal(controlView(v), undefined)
  assert.doesNotMatch(responseText('probe-picker'), /取消/)
  assert.doesNotMatch(responseText('probe-skipped'), /失败/)
  assert.doesNotMatch(responseText('illustrative-sensitive-data'), /sensitive/)
})

test('paired previews keep their own denominator and require a current matching authorization', () => {
  const d = report()
  const first = [{at:'2026-11-30T23:59:20Z',outcome:'received',rttMs:10}]
  const other = [{at:first[0].at,outcome:'timeout'}]
  d.monitor = {registration:'approved', state:'running', action:'monitor-stop', probing:true, canPassive:true,
    revision:d.controls.revision, samples:first, secondSamples:other}
  assert.equal(echoView(d,true),undefined)
  d.monitor.paired = true
  assert.equal(echoView(d).loss,'0%')
  assert.equal(echoView(d,true).loss,'100%')
  assert.equal(echoView(d,true).trend.series.length,0)
  d.monitor.canPair = true
  assert.equal(echoView(d,true),undefined)
  d.monitor.canPair = false
  d.connections.measuring='desk'
  d.connections.secondMeasuring='DESK'
  assert.equal(connectionView(d,true),undefined)
  d.monitor.revision='changed'
  assert.equal(echoView(d,true),undefined)
  assert.equal(echoView(d),undefined)
})

test('local echo preview rejects mismatched grants and shows a loss denominator only for valid probes', () => {
  const d = report()
  const rows = [
    { at: '2026-11-30T23:45:00Z', outcome: 'unavailable' },
    { at: '2026-11-30T23:50:00Z', outcome: 'canceled' },
    { at: '2026-11-30T23:55:00Z', outcome: 'received', rttMs: .004 },
    { at: '2026-12-01T00:00:00Z', outcome: 'timeout' },
  ]
  const m = d.monitor = { registration: 'approved', state: 'running', action: 'monitor-stop', probing: true,
    canPassive: true, revision: d.controls.revision, samples: rows.slice(0, 2) }
  assert.equal(echoView(d).loss, '暂无有效样本')
  m.samples = rows.slice(0, 3)
  assert.equal(echoView(d).loss, '0%')
  assert.equal(echoView(d).last.value, '<0.1 ms')
  m.samples = rows
  const v = echoView(d)
  assert.equal(v.loss, '50%')
  assert.deepEqual([v.valid, v.timeouts, v.canceled, v.unavailable, v.received], [2,1,1,1,1])
  assert.equal(v.last.value, '超时')
  for (const wrong of [{canPassive:false}, {probing:false}, {revision:'OTHER'}, {registration:'rejected'}, {state:'paused'}]) {
    assert.equal(echoView({...d,monitor:{...m,...wrong}}),undefined)
  }
  const good = rows[2]
  for (const bad of [null, {}, {...good, at:'2025-01-01T00:00:00Z'}, {...good, at:'2027-01-01T00:00:00Z'},
    {...good, outcome:'timeout'}, {...good, outcome:'error'}, {...good, rttMs:0}, {...good, rttMs:undefined}, {...good, rttMs:NaN}, {...good,rttMs:3001}]) {
    m.samples = [bad]
    assert.equal(echoView(d),undefined)
  }
  m.samples = [good,good]
  assert.equal(echoView(d),undefined)
  m.samples = Array.from({length:13}, (_,i)=>({...good,at:new Date(Date.parse(good.at)+i*1000).toISOString()}))
  assert.equal(echoView(d),undefined)
})
