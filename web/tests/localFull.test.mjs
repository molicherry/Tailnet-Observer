import test from 'node:test'
import assert from 'node:assert/strict'
import { localFullStatus } from '../src/localFull.ts'

test('only a standalone receiver with one well-formed local offer can install', () => {
  const offer = '2'.repeat(32)
  const valid = { state: 'ready', offer }
  assert.deepEqual(localFullStatus(valid, false), valid)
  for (const state of ['existing', 'review', 'installing', 'installed', 'unsupported']) {
    assert.deepEqual(localFullStatus({ state, offer }, true), { state })
  }
  for (const input of [null, {}, 'ready', { state: 'unexpected' }, { state: 'ready' },
    { state: 'ready', offer: 'unverified' }, { state: 'ready', offer: offer + '0' }]) {
    assert.throws(() => localFullStatus(input, false))
  }
  assert.throws(() => localFullStatus(valid, true))
  assert.throws(() => localFullStatus({ state: 'unarmed' }, true))
})
