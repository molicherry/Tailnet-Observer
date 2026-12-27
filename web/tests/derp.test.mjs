import assert from 'node:assert/strict'
import test from 'node:test'
import { actions, fresh, openPlan, permitted, size } from '../src/derp.ts'

test('relay controls require a fresh report from the intended Runner', () => {
  const n = { node: 'east', state: 'running', seen: 100 }
  const options = (state, now, plans = []) => actions.filter(a => permitted({ ...n, state }, a, now, plans))
  assert.deepEqual(options('running', 144), ['preflight', 'healthcheck', 'stop'])
  assert.deepEqual(options('stopped', 100), ['preflight', 'start'])
  assert.deepEqual(options('login', 100), ['preflight'])
  assert.deepEqual(options('unavailable', 100), [])
  assert.deepEqual(options('running', 145), [])
  assert.deepEqual(options('running', 99), [])
  assert.equal(fresh(n, 100), true)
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
