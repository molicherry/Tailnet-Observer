import test from 'node:test'
import assert from 'node:assert/strict'
import { parseSurvey, matchSurvey, newPairCode, spread, metric } from '../src/relaySurvey.ts'
import { testSurvey, timedSurvey } from './survey-fixture.mjs'

const read = data => parseSurvey(JSON.stringify(data))
const first = testSurvey()
const second = testSurvey('b', true)

test('pairing follows the relay rather than its ordinal, without changing raw samples', () => {
  const a = read(first), b = read(second)
  assert.deepEqual(a, first)
  assert.deepEqual(matchSurvey(a, b), { warning: '', pairs: [
    { a: 1, b: 2, estimate: 25e6 },
    { a: 2, b: 1, estimate: 74e6 },
  ] })
  assert.deepEqual(a, first)
  assert.deepEqual(b, second)
  assert.equal(spread(a.observation.sites[0]), '3 ms')
  assert.equal(metric(5), '<0.01 ms')
  assert.equal(newPairCode().length, 32)
  assert.notEqual(newPairCode(), newPairCode())
})

test('no complete claim for a missing side, a second copy or mismatched windows, sites or network', () => {
  assert.deepEqual(matchSurvey(read(first), null), { warning: '', pairs: [] })
  for (const change of [
    b => b.origin = first.origin, b => b.group = 'c'.repeat(32),
    b => b.relays[1] = 'd'.repeat(32),
    b => { b.observation.started_ms += 300001; b.observation.ended_ms += 300001 },
    b => {
      b.observation.status = 'canceled'
      b.observation.sites[0].outcome = 'canceled'
      b.observation.sites[0].verified_rounds_ns.pop()
    },
  ]) {
    const b = structuredClone(second)
    change(b)
    const result = matchSurvey(read(first), read(b))
    assert.equal(result.pairs.length, 0)
    assert.ok(result.warning)
  }
})

test('timeouts, identity errors and sub-tick completions do not become loss or zero-time samples', () => {
  for (const outcome of ['expired', 'timeout', 'disabled', 'unverified', 'complete']) {
    const b = structuredClone(second)
    const site = b.observation.sites[0]
    site.verified_rounds_ns.pop()
    site.outcome = outcome
    if (outcome === 'complete') site.below_clock_resolution++
    else b.observation.status = 'partial'
    const r = matchSurvey(read(first), read(b))
    assert.equal(r.pairs[0].estimate, 25e6)
    assert.equal(r.pairs[1].estimate, null)
  }
})

test('R11 uses the same candidate across overlapping assignments, without latency or routing claims', () => {
  for (const sent of [0, 1]) {
    const a = timedSurvey('a', false, sent), b = timedSurvey('b', true, sent)
    const check = (control) => {
      const pair = matchSurvey(read(a), read(b)).pairs[0]
      assert.deepEqual(pair, { a: 1, b: 2, estimate: null,
        timeout: { stage: sent ? 'first_round' : 'setup', control } })
    }
    check(true)
    b.observation.sites[0].outcome = 'close_failed'
    check(false)
    Object.assign(a.observation.sites[1], { outcome: 'timeout', rounds_started: 0, verified_rounds_ns: [] })
    Object.assign(b.observation.sites[0], { outcome: 'timeout', rounds_started: 0, verified_rounds_ns: [] })
    check(false)
    assert.equal(matchSurvey(read(a), read(b)).pairs[1].timeout.stage, 'setup')
    b.observation.started_ms += 3499
    b.observation.ended_ms += 3499
    check(false)
  }
})

test('R11 excludes incomplete, mixed-stage and nonoverlapping comparisons', () => {
  const a = timedSurvey()
  const none = candidate => {
    const b = read(candidate)
    assert.ok(b)
    assert.ok(matchSurvey(read(a), b).pairs.every(pair => !pair.timeout))
  }
  none(timedSurvey('b', true, 0))
  none(second)
  none(a)
  for (const outcome of ['canceled', 'unverified', 'expired', 'disabled', 'timeout', 'below', 'offset', 'other', 'timing']) {
    const b = timedSurvey('b', true)
    const site = b.observation.sites[1]
    if (outcome === 'offset' || outcome === 'timing') {
      const offset = outcome === 'offset' ? 3500 : 300000
      b.observation.started_ms += offset
      b.observation.ended_ms += offset
    } else if (outcome === 'timeout') {
      site.rounds_started = 2
      site.verified_rounds_ns = [14e6]
    } else if (outcome === 'below') {
      site.rounds_started = 2
      site.below_clock_resolution = 1
    } else if (outcome === 'other') {
      b.relays.reverse()
    } else {
      site.outcome = outcome
      if (outcome === 'canceled') b.observation.status = 'canceled'
    }
    none(b)
  }
})

test('reject adjacent content, unrecognized fields, impossible values and invalid timings', () => {
  const text = JSON.stringify(first)
  for (const v of [text + '\n' + text, 'x'.repeat(5000), text + ' note', '{}', 'null',
    text.replace('{','{"extra":"value",'), text.replace('{','{"origin":"duplicate",')]) assert.equal(parseSurvey(v), null)
  for (const change of [
    x => x.origin = x.relays[0], x => x.relays[0] = x.relays[1],
    x => x.relays.push('9'.repeat(32)), x => x.group = 'unknown',
    x => x.observation.method = 'icmp', x => x.observation.consent = 'automatic',
    x => x.observation.ended_ms += 100000, x => x.observation.ended_ms -= 1300,
    x => x.observation.sites[0].rounds_started = 1,
    x => x.observation.sites[1].position = 3,
    x => x.observation.sites[0].verified_rounds_ns[0] = 0,
    x => x.observation.sites[0].verified_rounds_ns[0] = 1.5,
    x => x.observation.sites[0].verified_rounds_ns.push(450),
    x => x.observation.status = 'partial', x => x.observation.sites[0].below_clock_resolution++,
  ]) {
    const v = structuredClone(first)
    change(v)
    assert.equal(read(v), null, change.toString())
  }
})
