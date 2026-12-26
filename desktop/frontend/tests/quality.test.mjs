import { test } from 'node:test'
import assert from 'node:assert/strict'
import { connectionView } from '../src/links.ts'
import { controlView, monitorView } from '../src/model.ts'
import { minuteText, previewsFor, readingState, readingText, recordLinks, traceLabel } from '../src/quality.ts'

const start = Date.parse('2026-12-01T00:00:00Z')
const stamp = seconds => new Date(start + seconds * 1000).toISOString()
const first = { name: 'desk', slot: 'AAAAAAAAAAAAAAAA', path: 'direct_ipv4', active: true, online: true }
const second = { name: 'lab', slot: 'BBBBBBBBBBBBBBBB', path: 'derp', active: true, online: true }

function sample() {
  const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
  return {
    at: stamp(0), network: { state: 'Running', peers: 3, active: 3, expired: 0 },
    platform: { windows_10_11_x64_target: true, native_arch: 'amd64', binary_arch: 'amd64', wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
    service: { state: 'running', location: 'companion' },
    controls: { actions: ['disconnect', 'logout'], revision, dns: true, routes: true, usingExit: false, advertising: false, unattended: true },
    connections: { measured: false, measuring: 'desk', secondMeasuring: 'lab',
      rows: [{ ...first, slot: 'CCCCCCCCCCCCCCCC' }, { ...second, measurement: 2 }, { ...first, measurement: 1 }] },
    monitor: { revision, registration: 'approved', state: 'running', action: 'monitor-stop',
      probing: true, canPassive: true, paired: true, samples: [
        { at: stamp(-3000), outcome: 'received', rttMs: 30 },
        { at: stamp(-2400), outcome: 'unavailable' },
        { at: stamp(-1800), outcome: 'received', rttMs: 10 },
        { at: stamp(-1200), outcome: 'canceled' },
        { at: stamp(-600), outcome: 'timeout' },
        { at: stamp(0), outcome: 'timeout' },
      ], secondSamples: [{ at: stamp(-300), outcome: 'received', rttMs: 3 }] },
  }
}

function read(data) {
  const links = connectionView(data, !!controlView(data))
  return previewsFor(data, links, monitorView(data))
}

test('ordinal scopes two previews despite equal names and reordered rows, independent of passive counters', () => {
  const d = sample()
  const other = sample()
  assert.deepEqual(previewsFor(d, other.connections, monitorView(d)), [])
  for (let i = 0; i < 2; i++) {
    const [one, two] = read(d)
    assert.equal(one.row.slot, first.slot)
    assert.equal(two.row.slot, second.slot)
    assert.deepEqual([one.data.loss, one.data.median, one.data.p95, one.data.jitter, one.data.trailingTimeouts],
      ['50%', '10 ms', '30 ms', '20 ms', 2])
    assert.deepEqual([two.data.loss, two.data.median, two.data.jitter, two.data.trailingTimeouts],
      ['0%', '3 ms', '—', 0])
    d.connections.rows.reverse()
  }
  const rows = d.connections.rows
  for (const change of [
    v => { delete v[2].measurement }, v => { v[0].measurement = 1 }, v => { v[2].measurement = '1' },
    v => { v[2].name = 'renamed' }, v => { v[2].online = false }, v => v.pop(),
  ]) {
    d.connections.rows = structuredClone(rows)
    change(d.connections.rows)
    const [one, two] = read(d)
    assert.equal(one.row, undefined)
    assert.equal(one.data.valid, 4)
    assert.equal(two.row.slot, second.slot)
  }
})

test('the one-hour probe boundary matches the native timestamp down to a nanosecond', () => {
  const d = sample()
  d.monitor.samples[0].at = '2026-11-30T23:00:00.000000001Z'
  assert.equal(read(d)[0].data.valid, 4)
  d.monitor.samples[0].at = '2026-11-30T23:00:00Z'
  assert.equal(read(d)[0].data, undefined)
  d.monitor.samples.shift()
  d.monitor.samples.at(-1).at = '2026-12-01T00:00:00.000000001Z'
  assert.equal(read(d)[0].data, undefined)
})

test('missing, excluded and invalid probes never claim loss, latency or a healthy connection', () => {
  const d = sample()
  const [unavailable] = d.monitor.samples.filter(s => s.outcome === 'unavailable')
  d.monitor.samples = [unavailable]
  const preview = read(d)[0].data
  assert.deepEqual([preview.loss, preview.jitter, preview.median, preview.p95], ['暂无有效样本', '—', '—', '—'])
  for (const samples of [[], undefined, [null], [{ at: stamp(0), outcome: 'received', rttMs: 0 }]]) {
    d.monitor.samples = samples
    assert.equal(read(d)[0].data, undefined)
  }
  for (const change of [{ registration: 'rejected' }, { revision: 'changed' }, { state: 'paused' },
    { canPassive: false }, { probing: false }, { canPair: true }]) {
    assert.deepEqual(read({ ...d, monitor: { ...d.monitor, ...change } }), [])
  }
  d.network.state = 'Stopped'
  assert.deepEqual(read(d), [])
})

test('minute history only records observations, separates activity from presence and retains observed transitions', () => {
  let history
  function add(seconds, patch = {}) {
    history = recordLinks(history, { rows: [{ ...first, ...patch }] }, stamp(seconds))
    return history.traces.get(first.slot)
  }
  const initial = add(55)
  assert.deepEqual(initial.changes, [])
  assert.equal(initial.minutes.length, 15)
  assert.equal(initial.minutes.filter(Boolean).length, 1)
  add(61, { active: false, path: 'unknown' })
  add(122, { path: 'unknown' })
  add(192, { path: 'peer_relay' })
  add(247, { online: false, active: false, path: 'unknown' })
  add(251)
  const trace = add(322, { path: 'derp', online: false })
  assert.deepEqual(trace.minutes.slice(-6).map(readingState), ['direct', 'idle', 'unknown', 'relay', 'direct', 'offline'])
  assert.equal(readingText(trace.minutes.at(-1)), '离线 · DERP 中继')
  assert.deepEqual(trace.changes.map(c => [c.at, c.online]), [[stamp(322), false], [stamp(251), true], [stamp(247), false]])
  assert.match(traceLabel(trace), /直连 2，未活跃 1，路径未知 1，中继 1，离线 1/)
  assert.equal(initial.minutes.filter(Boolean).length, 1)
  assert.deepEqual(Object.keys(trace.minutes.at(-1)).sort(), ['active', 'at', 'online', 'path'])
  assert.deepEqual(Object.keys(trace.changes[0]).sort(), ['at', 'online', 'stamp'])
  const gap = add(359)
  assert.equal(gap.changes.length, 4)
  const next = add(434)
  assert.equal(readingState(next.minutes.at(-2)), 'missing')
  for (let i = 1; i <= 24; i++) add(434 + i, { online: i % 2 === 0 })
  assert.equal(history.traces.get(first.slot).changes.length, 12)
  for (let i = 1; i <= 15; i++) add(458 + i * 60)
  assert.equal(history.traces.get(first.slot).changes.length, 0)
  assert.equal(history.traces.get(first.slot).minutes.filter(Boolean).length, 15)
})

test('a fresh native snapshot restores the tray timeline and never merges a previous handle', () => {
  const old = recordLinks(undefined, { rows: [second] }, stamp(10))
  const row = {
    ...first, slot: second.slot,
    timeline: [
      { ago: 0, at: stamp(900), states: ['direct_ipv4'], switches: 0 },
      { ago: 3, at: stamp(692), states: ['direct_ipv6', 'peer_relay', 'derp', 'direct_ipv4'], switches: 3 },
      { ago: 14, at: stamp(1), states: ['offline'], switches: 0 },
    ],
    presence: [{ at: stamp(100), online: true }],
  }
  const fresh = recordLinks(undefined, { rows: [row] }, stamp(900))
  const trace = fresh.traces.get(row.slot)
  assert.equal(trace.minutes.length, 15)
  assert.equal(trace.minutes.filter(Boolean).length, 3)
  assert.equal(readingState(trace.minutes[11]), 'switched')
  assert.match(minuteText(stamp(900), trace.minutes[11]), /3 次切换 · IPv6 直连 → 设备中继 → DERP 中继 → IPv4 直连/)
  assert.equal(minuteText(stamp(900), trace.minutes[12]), '无记录')
  assert.equal(trace.changes[0].online, true)
  assert.deepEqual(recordLinks(old, { rows: [row] }, stamp(900)), fresh)
  const reset = recordLinks(fresh, { rows: [{ ...row, timeline: [row.timeline[0]], presence: undefined }] }, stamp(901))
  assert.equal(reset.traces.get(row.slot).minutes.filter(Boolean).length, 1)
  assert.equal(reset.traces.get(row.slot).changes.length, 0)
})

test('legacy window history is dropped on missing rows, hidden or invalid reports, long gaps, account change or rollback', () => {
  const before = recordLinks(undefined, { rows: [first, second] }, stamp(0))
  const after = recordLinks(before, { rows: [{ ...first, online: false }] }, stamp(30))
  assert.equal(after.traces.size, 1)
  assert.equal(after.traces.get(first.slot).changes.length, 1)
  assert.equal(recordLinks(after), undefined)
  assert.equal(recordLinks(after, { rows: [first] }, 'invalid'), undefined)
  assert.equal(recordLinks(after, { rows: [] }, stamp(31)).traces.size, 0)
  for (const [row, at] of [[first, -1], [first, 106], [{ ...first, slot: 'ZZZZZZZZZZZZZZZZ' }, 31], [second, 31]]) {
    const trace = recordLinks(after, { rows: [row] }, stamp(at)).traces.get(row.slot)
    assert.equal(trace.changes.length, 0)
    assert.equal(trace.minutes.filter(Boolean).length, 1)
  }
})
