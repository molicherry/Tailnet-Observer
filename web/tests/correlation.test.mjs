import { test } from 'node:test'
import assert from 'node:assert/strict'
import { currentCorrelations } from '../src/correlation.ts'
import { evidenceSnapshot } from './correlation-fixture.mjs'

const now = Date.UTC(2026, 7, 9, 12, 10)
const stamp = s => new Date(now + s * 1000).toISOString()
const check = s => currentCorrelations(s, now)
test('two current observations, separate deadlines and no recomputation from presence', () => {
  const s = evidenceSnapshot(now)
  assert.deepEqual(check(s), s.correlations)
  s.correlations.findings[0].until = stamp(10)
  assert.equal(currentCorrelations(s, now + 10000).findings.length, 1)
  assert.equal(currentCorrelations(s, now + 58000), undefined)
  s.correlations = { ...s.correlations, state: 'check_clock', findings: [] }
  assert.deepEqual(check(s), s.correlations)
  assert.equal(check(evidenceSnapshot(now, false)), undefined)
})
test('ignore unscoped, stale, unsupported, or impossible correlations', () => {
  const edits = [
    s => { s.correlations.version = 'links-2' },
    s => { s.correlations.at = stamp(-2) },
    s => { s.collector.agent_id = 'elsewhere' },
    s => { s.collector.key_expired = true },
    s => { s.links[0].core = false },
    s => { s.links[0].activity = 'idle' },
    s => { s.links[0].key_expiry = stamp(-1) },
    s => { s.links[0].traffic_purpose = 'mixed' },
    s => { s.links[0].observer_server = true },
    s => { s.links[0].path = 'peer_relay' },
    s => { s.links[0].path_until = stamp(1) },
    s => { s.links[0].observed_at = stamp(-10) },
    s => { s.links.pop() },
    s => { s.roster.sources.push(s.roster.sources[0]) },
    s => { s.roster.sources[0].reporting_until = stamp(0) },
    s => { s.roster.sources[0].registered = false },
    s => { s.correlations.findings[0].evidence[1].first_relay = stamp(-31) },
    s => { s.correlations.findings[0].evidence[1].target = 'remote' },
    s => { s.correlations.findings[0].evidence.pop() },
    s => { s.correlations.findings[0].evidence[0].first_relay = stamp(-63) },
    s => { s.correlations.findings[1].evidence[0].field = 'online' },
    s => { s.correlations.findings[1].confidence = 'high' },
    s => { s.correlations.findings[1].missing.pop() },
    s => { s.correlations.findings[1].evidence[0].start = stamp(-72) },
    s => { s.correlations.findings[1].source = 'other' },
    s => { s.correlations.findings[1].evidence = [null] }
  ]
  for (const change of edits) {
    const s = evidenceSnapshot(now)
    change(s)
    assert.equal(check(s), undefined, String(change))
  }
})
