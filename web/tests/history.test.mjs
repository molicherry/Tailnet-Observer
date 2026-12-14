import { test } from 'node:test'
import assert from 'node:assert/strict'
import { columns, day, duration, hour, metrics, minute, validReport } from '../src/history.ts'

test('no denominator, idle, unknown activity and partial coverage remain distinct', () => {
  const empty = metrics({ gap: day })
  assert.deepEqual([empty.coverage, empty.directShare, empty.knownShare, empty.derpShare], ['—', '—', '—', '—'])
  const idle = metrics({ idle: 30000, unknown: 30000, gap: day - minute })
  assert.deepEqual([idle.coverage, idle.knownShare, idle.directShare], ['<0.1%', '—', '—'])
  const active = metrics({ active_unknown: minute })
  assert.deepEqual([active.knownShare, active.directShare, active.derpShare], ['0%', '—', '—'])
  assert.equal(metrics({ peer_relay: 30000 }).derpShare, '—')
  assert.equal(metrics({ direct_ipv6: day - 1 }).coverage, '>99.9%')
})

test('only known active time contributes to the direct and exclusive DERP denominators', () => {
  const r = metrics({ direct_ipv4: hour, direct_ipv6: hour, derp: hour, peer_relay: hour, mixed: hour,
    active_unknown: 5 * hour, idle: hour, unknown: hour, gap: 12 * hour })
  assert.deepEqual([r.covered, r.active, r.known, r.direct], [12, 10, 5, 2].map(n => n * hour))
  assert.deepEqual([r.coverage, r.knownShare, r.directShare, r.derpShare], ['50%', '50%', '40%', '20%'])
})

test('trend columns retain all gaps and use exact server time bounds', () => {
  const b = columns([{ gap: minute }, { peer_relay: 30000, direct_ipv4: 15000, gap: 15000 }], 123456, minute)
  assert.equal(b[0].start, 3456)
  assert.equal(b[0].end, b[1].start)
  assert.equal(b[1].end, 123456)
  assert.deepEqual(b[1].segments.map(s => [s.key, s.y, s.height]),
    [['direct_ipv4', 75, 25], ['peer_relay', 25, 50], ['gap', 0, 25]])
  assert.equal(duration(), '—')
  assert.equal(duration(75), '75 毫秒')
  assert.equal(duration(30500), '30.5 秒')
  assert.equal(duration(hour + minute + 2000), '1 小时 1 分 2 秒')
})

test('a mismatched direction or incomplete rollup cannot overwrite the link view', () => {
  const link = { target: 'other', observer_server: false }
  const r = { ...link, source: 'lite', start: new Date(0).toISOString(), end: new Date(day).toISOString(),
    samples: 1, excluded: 0, clock_lead: 0, limited: false, change_count: 0, changes: [],
    totals_ms: { gap: day }, hours_ms: Array.from({ length: 24 }, () => ({ gap: hour })),
    minutes_ms: Array.from({ length: 60 }, () => ({ gap: minute })) }
  assert.equal(validReport(r, 'lite', link), true)
  for (const value of [{ source: 'wrong' }, { target: 'unexpected' }, { observer_server: true },
    { totals_ms: { gap: day - 1 } }, { totals_ms: { gap: day - 1, idle: 1 } },
    { totals_ms: { gap: day, strange: 0 } }, { change_count: 1 }, { minutes_ms: [] }]) {
    assert.equal(validReport({ ...r, ...value }, 'lite', link), false)
  }
  r.minutes_ms[59] = { direct_ipv4: 1000, gap: minute - 1000 }
  assert.equal(validReport(r, 'lite', link), false)
})

test('date range, coverage denominator and minute expiration are independent', () => {
  const link = { target: 'peer', observer_server: false }
  const r = { ...link, source: 'local', start: new Date(0).toISOString(), end: new Date(7 * day).toISOString(),
    samples: 20000, excluded: 0, clock_lead: 0, limited: false, change_count: 0, changes: [],
    totals_ms: { gap: day * 7 }, hours_ms: Array.from({ length: 168 }, () => ({ gap: hour })),
    minutes_ms: Array.from({ length: 60 }, () => ({ gap: minute })) }
  assert.equal(validReport(r, 'local', link), false)
  assert.equal(validReport(r, 'local', link, 7 * day), true)
  assert.equal(metrics({ idle: 7 * day / 2 }, 7 * day).coverage, '50%')
  const archive = { ...r, aggregated: true, minutes_ms: [] }
  assert.equal(validReport(archive, 'local', link, 7 * day), false)
  assert.equal(validReport(archive, 'local', link, 7 * day, day), false)
  assert.equal(validReport(archive, 'local', link, 7 * day, 0), true)
})
