import { test } from 'node:test'
import assert from 'node:assert/strict'
import { project, modeName } from '../src/model.ts'
import { sourceRoute } from '../src/api.ts'
import { enrollmentID } from '../src/source.ts'
import { joinCommand } from '../src/collectors.ts'
import { validReport, metrics, countText, rttText, day, hour, minute } from '../src/history.ts'

const source = 'fc-' + 'f'.repeat(32)
const lite = 'lc-' + 'c'.repeat(32)
const target = { server_ip: '100.64.0.2', server_url: 'http://100.64.0.2:8080', server_node_id: 'observer', tailnet_id: 'network' }
const at = n => new Date(n).toISOString()

test('Windows and Linux Full require separate profiles and exact private reader routes', () => {
  assert.equal(modeName({ agent_id: source }), 'Full')
  assert.equal(modeName({ agent_id: lite }), 'Lite')
  assert.equal(sourceRoute(source, 'snapshot'), 'collectors/' + source + '/snapshot')
  for (const id of [source.slice(1), source + '/', 'fc-ABC', 'fc-' + 'z'.repeat(32)]) {
    assert.equal(enrollmentID(id), false)
  }
  for (const id of [source + '/', 'fc-../', 'fc-?', 'fc-#', 'fc-\\0', 'fc-%2f', 'fc-'.repeat(64)]) {
    assert.throws(() => sourceRoute(id, 'snapshot'))
  }
  const win = joinCommand(target, true, true)
  assert.equal(win, '.\\observer-agent-full.exe full-join "$env:LOCALAPPDATA\\TailnetObserver-Full" 100.64.0.2 observer network; if ($LASTEXITCODE -eq 0) { .\\observer-agent-full.exe full-run "$env:LOCALAPPDATA\\TailnetObserver-Full" }')
  assert.doesNotMatch(win, /lite|fallback|tailscale up|Collector|token|msiexec/i)
  assert.match(joinCommand({ ...target, server_ip: 'fd7a:115c:a1e0::3', server_url: 'https://private.example.test:8080' }, true, true),
    /fd7a:115c:a1e0::3 observer network --https private\.example\.test;/)
  for (const change of [
    { server_ip: '127.0.0.1' }, { server_node_id: 'observer; cmd' }, { tailnet_id: 'network$()' },
    { server_url: 'https://private.example.test:8080/' }, { server_url: 'https://secret@private.example.test:8080' },
  ]) assert.equal(joinCommand({ ...target, ...change }, true, true), '')
  const cmd = joinCommand(target, false, true)
  assert.match(cmd, /observer-agent-full full-join .*\.tailnet-observer-full.*100\.64\.0\.2 observer network && .*full-run/)
  assert.doesNotMatch(cmd, /lite|fallback|tailscale up/)
  assert.equal(joinCommand({ ...target, server_ip: '127.0.0.1' }, false, true), '')
  assert.match(joinCommand({ ...target, server_url: 'https://private.example.test:8080' }, false, true), /--https private\.example\.test/)
})

test('one device, two views, independent path expiry and no stale preference', () => {
  const other = { agent_id: lite, node_id: 'b', registered: true, sampled_at: at(0), fresh_until: at(40000) }
  const full = { ...other, mode: 'agent-full', agent_id: source, fresh_until: at(20000) }
  const c = { ...other, node_id: 'a', agent_id: 'local-lite', ips: [] }
  const selection = { comparable: true, preferred: source, outcome: 'conflict', observations: [
    { agent: source, mode: 'agent-full', path: 'derp', observed_at: at(0), path_until: at(20000) },
    { agent: lite, mode: 'agent-lite', path: 'direct_ipv4', observed_at: at(0), path_until: at(40000) },
  ] }
  const reverse = { core: true, target: 'a', activity: 'active', path: 'derp', confidence: 'high', evidence: 'observed', path_until: at(20000), selection }
  const snapshot = { collector: c, links: [{ target: 'b', ips: [], activity: 'idle', reverse }], roster: { sources: [c, full, other] } }
  const current = project(snapshot, 1000)
  assert.equal(current.nodes.length, 2)
  assert.equal(current.covered, 2)
  assert.equal(current.nodes[1].source.agent_id, source)
  assert.equal(current.links[0].reverse.path, 'derp')
  assert.equal(current.links[0].reverse.selection.outcome, 'conflict')
  const old = project(snapshot, 21000).links[0].reverse
  assert.equal(project(snapshot, 21000).covered, 2)
  assert.equal(project(snapshot, 21000).nodes[1].sourceFresh, false)
  assert.equal(old.path, 'unknown')
  assert.equal(old.selection.preferred, lite)
  assert.equal(old.selection.outcome, 'single_observed')
  assert.equal(project(snapshot, 41000).links[0].reverse.selection.preferred, undefined)
  selection.comparable = false
  assert.equal(project(snapshot, 1000).links[0].reverse.selection.preferred, undefined)
})

test('Full traffic enforces source, bounded windows, exact integers and observed zero', () => {
  const link = { target: 'other', core: true, observer_server: false }
  const paths = ['direct_ipv4', 'direct_ipv6', 'peer_relay', 'derp'].map(path => ({
    path, tx_bytes: '0', rx_bytes: '18446744073709551615', tx_packets: '0', rx_packets: '234',
  }))
  const traffic = { intervals: 1, covered_ms: 30000, breaks: 0, resets: 0, event_gaps: 0, events_limited: false, paths,
    events: [{ event: 'path.selected', at: at(1000), previous: 'unknown', current: 'direct_ipv4' }] }
  const r = { ...link, source: 'collector', start: at(0), end: at(day), samples: 2, excluded: 0, clock_lead: 0,
    limited: false, change_count: 0, changes: [], traffic, totals_ms: { gap: day },
    hours_ms: Array.from({ length: 24 }, () => ({ gap: hour })), minutes_ms: Array.from({ length: 60 }, () => ({ gap: minute })) }
  assert.equal(validReport(r, 'collector', link), true)
  const probe = { at: at(3000), method: 'disco', trigger: 'direct_to_derp', outcome: 'received',
    path: 'derp', attempt: 2, hourly_session: 3, rtt_ms: 12.5 }
  const timeout = { ...probe, at: at(1000), attempt: 1, outcome: 'timeout', path: 'unknown', rtt_ms: null }
  const observed = { ...r, probes: [timeout, probe] }
  assert.equal(validReport(observed, 'collector', link), false)
  assert.equal(validReport(observed, 'collector', link, day, undefined, true), true)
  assert.equal(rttText(0.004), '<0.1 ms')
  assert.equal(rttText(12.54), '12.5 ms')
  assert.equal(rttText(null), '—')
  assert.equal(rttText(0), '—')
  for (const wrong of [
    [probe, timeout], Array(257).fill(probe), [{ ...probe, path: 'untrusted' }],
    [{ ...probe, trigger: 'constructor' }], [{ ...probe, rtt_ms: 0 }], [{ ...probe, rtt_ms: Infinity }],
    [{ ...probe, at: at(day + 1) }], [{ ...probe, hourly_session: 13 }], [{ ...probe, trigger: 'focus' }],
    [{ ...timeout, path: 'direct_ipv4' }], [{ ...timeout, rtt_ms: 0 }], [{ ...probe, address: 'unexpected' }],
  ]) assert.equal(validReport({ ...observed, probes: wrong }, 'collector', link, day, undefined, true), false)
  assert.equal(validReport(r, 'collector', { ...link, core: false }), false)
  assert.equal(countText('18446744073709551615'), '18,446,744,073,709,551,615')
  assert.equal(countText('0'), '0')
  assert.equal(countText('18446744073709551616'), '—')
  assert.equal(metrics({ direct_ipv4: 1 }, day, true).derpShare, '0%')
  assert.equal(metrics({ idle: 1 }, day, true).derpShare, '—')
  for (const change of [
    { paths: [] }, { covered_ms: day + 1 }, { intervals: 0 }, { resets: 1 }, { events: [null] },
    { events: [{ ...traffic.events[0], at: at(-1) }] }, { events: Array(101).fill(traffic.events[0]) },
    { events: [{ ...traffic.events[0], previous: 'derp' }] },
    { events: [{ ...traffic.events[0], previous: 'derp', event: 'path.degraded' }] },
    { events: [...traffic.events, { ...traffic.events[0], at: at(999) }] },
    { paths: [paths[1], ...paths.slice(1)] }, { paths: [{ ...paths[0], tx_bytes: 0 }, ...paths.slice(1)] },
    { paths: [{ ...paths[0], rx_packets: '-1' }, ...paths.slice(1)] },
  ]) assert.equal(validReport({ ...r, traffic: { ...traffic, ...change } }, 'collector', link), false)
  assert.equal(validReport({ ...r, traffic: { ...traffic, paths: [], intervals: 0, covered_ms: 0 } }, 'collector', link), true)
})

test('history keeps sub-millisecond ordering and the different event and probe endpoints', () => {
  const link = { target: 'other', core: true, observer_server: false }
  const start = '2026-01-01T00:00:00.0005Z'
  const end = '2026-01-02T00:00:00.0005Z'
  const before = '2026-01-02T00:00:00.000499999Z'
  const after = '2026-01-02T00:00:00.000500001Z'
  const event = { event: 'path.selected', at: end, previous: 'unknown', current: 'derp' }
  const probe = { at: before, method: 'disco', trigger: 'focus', outcome: 'received',
    path: 'derp', attempt: 1, hourly_session: 1, rtt_ms: 12 }
  const traffic = { intervals: 0, covered_ms: 0, breaks: 0, resets: 0, event_gaps: 0, events_limited: false,
    paths: [], events: [event] }
  const report = { ...link, source: 'collector', start, end, samples: 1, excluded: 0, clock_lead: 0,
    limited: false, change_count: 0, changes: [], traffic, probes: [probe], totals_ms: { gap: day },
    hours_ms: Array.from({ length: 24 }, () => ({ gap: hour })), minutes_ms: Array.from({ length: 60 }, () => ({ gap: minute })) }
  const valid = patch => validReport({ ...report, ...patch }, 'collector', link, day, undefined, true)
  assert.equal(valid({}), true)
  assert.equal(valid({ probes: [{ ...probe, at: start }] }), true)
  assert.equal(valid({ probes: [{ ...probe, at: end }] }), false)
  assert.equal(valid({ probes: [{ ...probe, at: '2026-01-01T00:00:00.000499999Z' }] }), false)
  assert.equal(valid({ traffic: { ...traffic, events: [{ ...event, at: after }] } }), false)
  assert.equal(valid({ traffic: { ...traffic, events: [event, { ...event, at: before }] } }), false)
  assert.equal(valid({ end: after }), false)
  assert.equal(valid({ end: '2026-01-02T00:00:00.0005000001Z' }), false)
  const change = { previous: before, at: end, from: 'derp', to: 'direct_ipv4', return_after_ms: null }
  assert.equal(valid({ change_count: 1, changes: [change] }), true)
  assert.equal(valid({ change_count: 1, changes: [{ ...change, previous: after }] }), false)
})
