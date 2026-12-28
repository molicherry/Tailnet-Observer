import { test } from 'node:test'
import assert from 'node:assert/strict'
import { byteText, confirmedQuality, lossText, validStats } from '../src/quality.ts'
import { display, parsePreferences, prefer } from '../src/preferences.ts'
import { activities, probeLabel, samplingPeriod } from '../src/model.ts'
import { ui } from '../src/locale.ts'
import { jitterText } from '../src/history.ts'
import { validPassive, passiveLoss, passiveTime } from '../../ui/passive.ts'

const first = '2026-01-02T03:00:00Z'
const last = '2026-01-02T03:00:30Z'
const samples = [
  { at: first, outcome: 'timeout', path: 'unknown', rtt_ms: null },
  { at: last, outcome: 'received', path: 'unknown', rtt_ms: 29 },
]
const latency = { path: 'unknown', count: 1, p50_ms: 29, p95_ms: 29, p99_ms: 29 }
const probes = { method: 'icmp', first, last, sent: 2, received: 1, timed_out: 1,
  excluded: 0, loss_percent: 50, paths: [latency], limited: false }
const traffic = { start: first, end: last, covered_ms: 30000, tx_bytes: '4096', rx_bytes: '0', tx_packets: '4', rx_packets: '0' }

test('live probe completions are a method-bound subset of the same interval, down to 1 ns', () => {
  const v = { method: 'icmp', first: last, last, received: 1, timed_out: 0 }
  const quality = { traffic, probes, interval_probes: v }
  const check = (patch, p = probes, monitor = false) =>
    confirmedQuality({ ...quality, interval_probes: { ...v, ...patch }, probes: p }, 'Full', last, monitor)
  assert.deepEqual(check({}), quality)
  const left = first.replace('Z', '.000000001Z')
  assert.equal(check({first: left, last: left}).interval_probes.first, left)
  for (const patch of [
    {first, last:first}, {first: last.replace('Z','.000000001Z')}, {first:left}, {first:'invalid'},
    {method:'disco'}, {received:-1}, {received:null}, {timed_out:1}, {received:0}, {received:0.5},
  ]) assert.deepEqual(check(patch), { traffic, probes })
  assert.equal(check({}, {...probes, limited:true}).interval_probes, undefined)
  assert.equal(check({}, probes, true).interval_probes, undefined)
  assert.equal(confirmedQuality({ ...quality, traffic:undefined }, 'Full', last).interval_probes, undefined)
  assert.equal(confirmedQuality({ ...quality, probes:undefined }, 'Full', last).interval_probes, undefined)
  const disco = { ...v, first:left, method:'disco', timed_out:1 }
  const data = {traffic, probes:{...probes, method:'disco'}, interval_probes:disco}
  assert.deepEqual(confirmedQuality(data, 'Embedded', last), data)
  assert.equal(confirmedQuality({...data, probes:{...data.probes, first:last}}, 'Embedded', last).interval_probes, undefined)
})

test('only verified Full intervals can expose inbound gaps and same-path heartbeat statistics', () => {
  const path = { path: 'direct_ipv6', count: 2, p50_ms: 11, p95_ms: 18, p99_ms: 18, jitter_ms: 7 }
  const passive = { intervals: 1, positions: 500, missing: 2, loss_percent: 0.4, paths: [path], limited: false }
  assert.deepEqual(confirmedQuality({ probes, passive, traffic }, 'Full', last), { probes, passive, traffic })
  assert.deepEqual(confirmedQuality({ passive, traffic }, 'Embedded', last), { traffic, probes: undefined })
  assert.equal(confirmedQuality({ passive }, 'Full', last), undefined)
  assert.equal(confirmedQuality({ passive, traffic }, 'Full', first), undefined)
  for (const change of [{ positions: 0 }, { missing: null }, { missing: 501 }, { loss_percent: 0 },
    { intervals: 2 }, { positions: 501 }, { paths: [], limited: true }, { paths: [path, path] },
    ...[{ path: 'derp' },{ count: 1 },{ count: 25 },{ p50_ms: 0 },{ jitter_ms: null },{ p95_ms: 9 }].map(p => ({ paths: [{...path, ...p}] }))]) {
    const data = { ...passive, ...change }
    assert.equal(validPassive(data), false)
    assert.deepEqual(confirmedQuality({ probes, passive: data, traffic }, 'Full', last), { probes, traffic })
  }
  assert.equal(validPassive({ ...passive, positions: 0, missing: 0, loss_percent: null }), true)
  assert.equal(validPassive({ ...passive, paths: [] }), true)
  assert.equal(validPassive({ ...passive, intervals: 2, paths: [{ ...path, jitter_ms: null }] }, 2), true)
  assert.deepEqual([null, 0, 0.0001, 0.075, 99.9999, 100].map(passiveLoss), ['—', '0%', '<0.01%', '0.08%', '>99.99%', '100%'])
  assert.deepEqual([null, 0, 0.001, 1.25].map(passiveTime), ['—', '0 ms', '<0.01 ms', '1.25 ms'])
})

test('confirmed quality keeps traffic and probes independent and tied to their source', () => {
  assert.deepEqual(confirmedQuality({ probes, traffic }, 'Full', last), { probes, traffic })
  assert.equal(confirmedQuality({ probes, traffic }, 'Lite', last), undefined)
  assert.equal(confirmedQuality({ probes }, 'Embedded', last), undefined)
  assert.equal(confirmedQuality({ probes }, 'Full', last, true), undefined)
  assert.equal(confirmedQuality({ probes, traffic }, 'Full', first), undefined)
  assert.equal(confirmedQuality({ probes: { ...probes, first: '2026-01-01T00:00:00Z' } }, 'Full', last), undefined)
  assert.equal(confirmedQuality({ probes: { ...probes, method: 'disco' } }, 'Embedded', last).probes.sent, 2)
  for (const bad of [{ covered_ms: 0 }, { covered_ms: 32000 }, { covered_ms: 60000 }, { tx_bytes: 42 },
    { rx_packets: '-1' }, { tx_bytes: '01' }, { rx_bytes: '18446744073709551616' }]) {
    assert.deepEqual(confirmedQuality({ probes, traffic: { ...traffic, ...bad } }, 'Full', last), { probes, traffic: undefined })
  }
  assert.equal(byteText(traffic.tx_bytes), '4 KiB')
  assert.equal(byteText(traffic.rx_bytes), '0 B')
})
test('an unmeasured loss rate is distinct from no timeouts and path attribution is checked', () => {
  assert.equal(validStats(probes, 'icmp', samples), true)
  const unavailable = { ...probes, paths: [], sent: 0, received: 0, timed_out: 0, excluded: 2, loss_percent: null }
  assert.equal(validStats(unavailable, 'icmp'), true)
  assert.equal(lossText(unavailable), '—')
  assert.equal(lossText({ loss_percent: 0 }), '0%')
  for (const bad of [{ method: 'disco' }, { timed_out: 2 }, { loss_percent: 0 }, { sent: 3 }, { excluded: 255 },
    { paths: [{ ...latency, path: 'direct_ipv4' }] }, { paths: [{ ...latency, p99_ms: 30 }] }]) {
    assert.equal(validStats({ ...probes, ...bad }, 'icmp', samples), false)
  }
  assert.equal(validStats({ ...unavailable, loss_percent: 0 }, 'icmp'), false)
})
test('jitter follows consecutive valid replies and preserves measured zero', () => {
  assert.equal(jitterText(0), '0 ms')
  assert.equal(jitterText(null), '—')
  assert.equal(jitterText(0.01), '<0.1 ms')
  assert.equal(validStats({ ...probes, paths: [{ ...latency, jitter_ms: 0 }] }, 'icmp', samples), false)
  const check = jitter_ms => validStats({
    ...probes, received: 3, sent: 4, loss_percent: 25,
    paths: [{ path: 'unknown', count: 3, p50_ms: 14, p95_ms: 18, p99_ms: 18, jitter_ms }],
  }, 'icmp', [
    { ...samples[1], at: first, rtt_ms: 10 }, { ...samples[0], at: '2026-01-02T03:00:10Z' },
    { ...samples[1], at: '2026-01-02T03:00:20Z', rtt_ms: 18 }, { ...samples[1], rtt_ms: 14 },
  ])
  assert.equal(check(6), true)
  for (const bad of [0, 4, NaN, -1, '6', 3000, null]) assert.equal(check(bad), false)
})
test('display choices are strict, local and update previously created labels', () => {
  const source = { sampled_at: first, sample_seconds: 10, agent_id: 'example' }
  assert.equal(samplingPeriod(source), '10 秒')
  assert.equal(samplingPeriod({ ...source, sample_seconds: 90 }), '')
  assert.equal(samplingPeriod({ ...source, sample_seconds: undefined }), '')
  assert.equal(samplingPeriod({ ...source, mode: 'agent-embedded' }), '')
  const defaults = { locale: 'zh-CN', theme: 'system', refresh: 15 }
  for (const raw of [null, '[]', 'bad', '{"theme":"custom","locale":"de","refresh":-1}', ' '.repeat(129)]) {
    assert.deepEqual(parsePreferences(raw), defaults)
  }
  assert.deepEqual(parsePreferences('{"theme":"dark","locale":"en","refresh":60,"extra":"discard"}'),
    { theme: 'dark', locale: 'en', refresh: 60 })
  prefer('locale', 'en')
  assert.equal(samplingPeriod(source), '10 s')
  prefer('refresh', 2)
  assert.equal(display.refresh, 15)
  assert.equal(ui(' 网络概览 '), ' Overview ')
  assert.equal(activities.idle, 'Idle')
  assert.equal(probeLabel({ probe_mode: 'passive' }), 'Passive')
  assert.equal(probeLabel({ probe_mode: 'adaptive' }), 'Local probes enabled')
  prefer('locale', 'zh-CN')
  assert.equal(activities.idle, '空闲')
  assert.equal(probeLabel({}), '探测模式未知')
})
