import { test } from 'node:test'
import assert from 'node:assert/strict'
import { validReceipts } from '../src/receipts.ts'

const clock = '2025-03-02T12:00:00Z'
const first = {sampled_at: '2025-03-02T10:00:00Z', received_at: '2025-03-02T11:59:59.1Z', relation: 'first'}
const second = {sampled_at: '2025-03-02T10:00:30Z', received_at: '2025-03-02T11:59:59.100000003Z', relation: 'advanced'}
const window = (...samples) => ({server_time: clock, samples})

test('retained reports are bounded and have UTC instants, not delivery delays', () => {
  assert.equal(validReceipts(window()), true)
  assert.equal(validReceipts(window(first, second)), true)
  assert.equal(validReceipts(window({...first, received_at: first.sampled_at}, {...second, received_at: first.sampled_at, relation: 'unordered'})), true)
  for (const relation of ['unknown','gap','session','unordered']) {
    assert.equal(validReceipts(window(first, {...second, received_at: first.sampled_at, relation})), true)
  }
  const undated = {...second, relation: 'unknown'}
  assert.equal(validReceipts(window(first, second, undated, undated)), true)
  assert.equal(validReceipts(window(first, second, undated, undated, undated)), false)
})

test('malformed evidence cannot render a progress label', () => {
  for (const data of [null, [], {}, {server_time: clock, samples: {}}, window(null), window(second), window(first, first),
      {...window(first), server_time:'2025-02-30T12:00:00Z'}]) assert.equal(validReceipts(data), false)
  for (const patch of [
    {relation:'constructor'}, {relation:'<script>'}, {sampled_at:'2025-02-29T00:00:00Z'},
    {sampled_at:first.sampled_at}, {received_at:first.received_at}, {sampled_at:1234},
    {sampled_at:'2025-03-02T09:59:59Z',relation:'unordered'},
    {received_at:'2025-03-02T12:00:00.000000001Z'}, {received_at:'2025-03-02T11:59:59.099999999Z'},
  ]) assert.equal(validReceipts(window(first, {...second,...patch})), false)
})
