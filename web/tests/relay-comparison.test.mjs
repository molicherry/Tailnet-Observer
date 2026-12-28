import test from 'node:test'
import assert from 'node:assert/strict'
import { changesToReview, validComparison, shareChange, usage, portion, reachability, latency, excluded } from '../src/relayComparison.ts'

const volume = { tx: '1000', rx: '0', derp_tx: '10', derp_rx: '0' }
const samples = { samples: 2, p50_ms: 2, p95_ms: 3 }
const ping = { method: 'icmp', sent: 4, received: 2, all: samples, excluded: 1 }
const blank = { covered_ms: 0, known_ms: 0, unknown_ms: 3600000, idle_ms: 0, derp_ms: 0,
  breaks: 0, event_gaps: 0, limited: false, probes: [], probes_limited: false }
const period = { ...blank, covered_ms: 60000, known_ms: 30000, unknown_ms: 3570000, derp_ms: 30000, volume, probes: [ping] }
const data = { source: 'a', target: 'b', cut: 36000, hours: 1, before: blank, after: period }

test('both comparison periods must prove the same source, direction, clock and bounds', () => {
  const valid = payload => validComparison(payload, 'a', 'b', 36000, 1)
  assert.ok(valid(data))
  for (const change of [{ source: 'c' }, { target: 'a' }, { cut: 36060 }, { hours: 2 }, { before: null }]) {
    assert.ok(!valid({ ...data, ...change }))
  }
  for (const change of [{ derp_ms: 60000 }, { covered_ms: 3600001 }, { unknown_ms: 0 }, { idle_ms: 1 }, { volume: undefined },
    { probes: [ping, ping] }, { probes: [{ ...ping, derp: samples }] }, { probes: [{ ...ping, sent: 1 }] },
    { probes: [{ ...ping, all: { ...samples, p50_ms: 4 } }] }, { probes: [{ ...ping, received: 0 }] },
    ...[{ tx: 1000 }, { derp_tx: '1001' }, { rx: '01' }, { derp_tx: '-1' },
      { tx: '73786976294838206461' }].map(p => ({ volume: { ...volume, ...p } }))]) {
    assert.ok(!valid({ ...data, after: { ...period, ...change } }))
  }
})

test('selection is not proof of traffic and missing periods do not generate false improvements', () => {
  assert.deepEqual(usage(undefined), { label: '—', observed: false })
  assert.deepEqual(usage({ ...volume, tx: '0', derp_tx: '0' }), { label: '—', observed: false })
  assert.deepEqual(usage({ ...volume, derp_tx: '0' }), { label: '0%', observed: false })
  assert.deepEqual(usage({ tx: '2', rx: '10', derp_tx: '2', derp_rx: '1' }), { label: '25%', observed: true })
  assert.equal(shareChange(blank, period), '—')
  assert.equal(shareChange(period, { ...period, limited: true }), '—')
  const more = { ...period, volume: { ...volume, derp_tx: '200' } }
  assert.equal(shareChange(period, more), '+19')
  assert.equal(shareChange(more, period), '−19')
  assert.equal(shareChange(period, period), '0')
  const max = (1n << 64n) - 1n
  assert.equal(portion(max - 1n, max), '>99.9%')
  assert.equal(portion(1n, max), '<0.1%')
  assert.equal(portion(1n, 6n), '16.7%')
  assert.equal(portion(max, max), '100%')
})

test('direct, unknown and DERP responses never share a site-specific latency label', () => {
  assert.equal(reachability(period, 'icmp'), '50% · 2/4')
  assert.equal(excluded(period), 1)
  assert.equal(latency(period, 'icmp', true), '—')
  assert.equal(latency(period, 'icmp'), '2 / 3 ms · n=2')
  assert.equal(reachability(period, 'disco'), '—')
  const disco = { ...ping, method: 'disco', derp: { samples: 1, p50_ms: 3, p95_ms: 3 } }
  const after = { ...period, probes: [ping, disco] }
  assert.ok(validComparison({ ...data, after }, 'a', 'b', 36000, 1))
  assert.equal(latency(after, 'disco', true), '3 / 3 ms · n=1')
  const timeout = { ...period, probes: [{ method: 'disco', sent: 2, received: 0, excluded: 0 }] }
  assert.equal(reachability(timeout, 'disco'), '0% · 0/2')
  assert.equal(latency(timeout, 'disco', true), '—')
})

test('R12 compares like evidence without inferring a relay path for timeouts', () => {
  const timed = (n, p95) => ({ samples: n, p50_ms: 13, p95_ms: p95 })
  const probe = (method, sent, received, rtt) => ({ method, sent, received, excluded: 1, all: timed(received, 90),
    derp: method === 'disco' ? timed(received, rtt) : undefined })
  const a = { ...period, probes: [probe('icmp', 6, 6), probe('disco', 7, 7, 25)] }
  const b = { ...period, probes: [probe('disco', 8, 8, 80), probe('icmp', 10, 8)] }
  const compare = (before, after) => changesToReview({ ...data, before, after })
  assert.deepEqual(compare(a, b), [
    { method: 'icmp', metric: 'reachability', before: '100% · 6/6', after: '80% · 8/10' },
    { method: 'disco', metric: 'derp_p95', before: '25 ms · n=7', after: '80 ms · n=8' }
  ])
  assert.deepEqual(compare(b, a), [])
  assert.deepEqual(compare(a, a), [])
  for (const change of [{ breaks: 1 }, { limited: true }, { probes_limited: true }, { event_gaps: 1 },
    { probes: [] }, { probes: [probe('disco', 4, 3, 80), probe('icmp', 4, 1)] },
    { volume: { ...volume, derp_tx: '0' } }, { covered_ms: 0 }]) {
    assert.deepEqual(compare(a, { ...b, ...change }), [])
  }
  const notEnough = { ...b, probes: [probe('disco', 8, 4, 90)] }
  assert.deepEqual(compare(a, notEnough).map(v => v.metric), ['reachability'])
  const onlyICMP = { ...a, probes: [probe('icmp', 7, 7)] }
  assert.deepEqual(compare(onlyICMP, notEnough), [])
})
