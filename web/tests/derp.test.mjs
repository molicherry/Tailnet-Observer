import assert from 'node:assert/strict'
import test from 'node:test'
import { budgetCurrent, budgetValid, findMonth, monthlyBytes, offsetLabel, quotaPercent, actions, fresh, reportLabel, openPlan, permitted, size } from '../src/derp.ts'

test('relay controls require a fresh report from the intended Runner', () => {
  const n = { node: 'east', state: 'running', seen: 100, checked: 100 }
  const options = (state, now, plans = []) => actions.filter(a => permitted({ ...n, state }, a, now, plans))
  assert.deepEqual(options('running', 144), ['preflight', 'healthcheck', 'stop'])
  assert.deepEqual(options('stopped', 100), ['preflight', 'start'])
  assert.deepEqual(options('login', 100), ['preflight'])
  assert.deepEqual(options('unavailable', 100), [])
  assert.deepEqual(options('running', 145), [])
  assert.deepEqual(options('running', 99), [])
  assert.equal(fresh(n, 100), true)
  assert.equal(reportLabel(n, 145), 'Runner 失联')
  assert.equal(reportLabel(n, 100), '正在监听')
  assert.equal(reportLabel({ ...n, checked: undefined, state: 'unavailable' }, 100), '中继无响应')
  assert.equal(reportLabel({ ...n, checked: 55 }, 100), '检查已过期')
  assert.equal(reportLabel({ ...n, checked: 106 }, 120), '检查时钟超前')
  assert.equal(reportLabel({ ...n, checked: undefined }, 100), '缺少检查时间')
  assert.equal(fresh({ ...n, checked: 105 }, 100), true)
  for (const checked of [undefined, 0, 55, 106, NaN, Infinity, 99.5]) {
    const bad = { ...n, checked }
    assert.equal(fresh(bad, 100), false)
    assert.deepEqual(actions.filter(a => permitted(bad, a, 100, [])), [])
  }
  assert.equal(fresh({ ...n, checked: 56 }, 100), true)
  assert.equal(fresh({ ...n, checked: 56 }, 101), false)
  assert.equal(fresh({ ...n, seen: 97, checked: 100 }, 142), false)
  assert.equal(fresh({ ...n, seen: 101, checked: 107 }, 144), false)
  assert.equal(fresh({ ...n, seen: 0 }, 1), false)
  for (const phase of ['awaiting_approval', 'approved', 'awaiting_commit', 'confirming', 'rollback_pending', 'reconciling']) {
    const p = { node: 'east', phase }
    assert.equal(openPlan([p], 'east'), p)
    assert.deepEqual(options('running', 101, [p]), [])
    assert.equal(openPlan([p], 'west'), undefined)
  }
  for (const phase of ['completed', 'cancelled', 'failed', 'rolled_back']) {
    assert.equal(openPlan([{ node: 'east', phase }], 'east'), undefined)
  }
})

test('no invented relay samples and no lossy byte values', () => {
  for (const value of [undefined, null, -1, NaN, 2 ** 53]) assert.equal(size(value), '—')
  assert.equal(size(0), '0 B')
  assert.equal(size(1536), '1.5 KiB')
  assert.equal(size(1024 ** 4), '1 TiB')
})

test('usage and quota labels preserve unobserved and sub-percent readings', () => {
  for (const invalid of [undefined, null, '', 0, 1024, '01', '-1', '5.5', '0x01', '9999999999999999999']) {
    assert.equal(monthlyBytes(invalid), '—')
  }
  assert.equal(monthlyBytes('0'), '0 B')
  assert.equal(monthlyBytes('1536'), '1.5 KiB')
  assert.equal(monthlyBytes('9223372036854775807'), '8 EiB')
  const m = { node: 'east', revision: 'a', start: 50, end: 500, last: 100, current: true, budget: { limit_gib: 10 },
    covered_seconds: 20, counted_bytes: '0', percent: 0 }
  assert.equal(findMonth({ usage: [m] }, m), m)
  assert.equal(findMonth({ usage: [m] }, { ...m, revision: 'b' }), undefined)
  assert.equal(findMonth({ usage: [m] }, { ...m, node: 'west' }), undefined)
  assert.equal(findMonth(null, m), undefined)
  assert.equal(quotaPercent(m), '0%')
  assert.equal(quotaPercent({ ...m, counted_bytes: '25' }), '<1%')
  assert.equal(quotaPercent({ ...m, covered_seconds: 0 }), '—')
  assert.equal(quotaPercent({ ...m, budget: { limit_gib: 0 } }), '—')
  assert.equal(quotaPercent({ ...m, percent: 100 }), '≥100%')
  assert.equal(budgetCurrent({ ...m, current: false }, 101), false)
  assert.equal(budgetCurrent(m, 99), false)
  assert.equal(budgetCurrent(m, 190), true)
  assert.equal(budgetCurrent(m, 191), false)
  assert.equal(budgetCurrent({ ...m, last: 499 }, 500), false)
})

test('cycle settings use quarters of an hour and bounded whole days and GiB', () => {
  const budget = { limit_gib: 0, direction: 'out', cycle_day: 1, offset_minutes: -720 }
  assert.equal(budgetValid(budget), true)
  assert.equal(budgetValid({ limit_gib: 1048576, direction: 'both', cycle_day: 31, offset_minutes: 840 }), true)
  for (const change of [{ limit_gib: '' }, { limit_gib: 0.5 }, { limit_gib: -1 }, { limit_gib: 1048577 },
    { cycle_day: 0 }, { cycle_day: 32 }, { offset_minutes: 841 }, { offset_minutes: -735 },
    { offset_minutes: 1 }, { direction: 'all' }]) assert.equal(budgetValid({ ...budget, ...change }), false)
  assert.equal(offsetLabel(345), 'UTC+05:45')
  assert.equal(offsetLabel(-210), 'UTC−03:30')
})
