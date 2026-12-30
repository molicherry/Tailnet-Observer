import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ApiError, historyWaitSeconds, request, sourceRoute } from '../src/api.ts'

test('the history wait covers other views without suppressing snapshots or revocation', async t => {
  const old = globalThis.window
  globalThis.window = globalThis
  t.after(() => {
    if (old === undefined) delete globalThis.window
    else globalThis.window = old
  })
  let now = 700
  t.mock.method(performance, 'now', () => now)
  const full = sourceRoute('fc-' + 'a'.repeat(32), 'links/peer/history')
  const embedded = sourceRoute('ec-' + 'a'.repeat(32), 'links/peer/history/7d')
  const seen = []
  const limited = e => e instanceof ApiError && e.status === 429
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    seen.push([path, options.method])
    if (seen.length === 1) return new Response(null, { status: 429, headers: { 'Retry-After': '60' } })
    if (seen.length === 5) return new Response(null, { status: 429, headers: { 'Retry-After': 'invalid' } })
    return new Response(null, { status: 204 })
  })
  await assert.rejects(request(full), limited)
  assert.equal(historyWaitSeconds(), 60)
  await assert.rejects(request(embedded), limited)
  await assert.rejects(request('receipts'), limited)
  await assert.rejects(request(sourceRoute('fc-' + 'b'.repeat(32), 'receipts')), limited)
  await assert.rejects(request('links/peer/history/range/1/2'), limited)
  await request('snapshot')
  await request('collectors/revoke', undefined, { agent_id: 'synthetic' })
  now += 59999
  assert.equal(historyWaitSeconds(), 1)
  await assert.rejects(request(full), limited)
  assert.deepEqual(seen, [
    ['/api/web/v1/' + full, 'GET'],
    ['/api/web/v1/snapshot', 'GET'],
    ['/api/web/v1/collectors/revoke', 'POST'],
  ])
  now++
  assert.equal(historyWaitSeconds(), 0)
  await request(embedded)
  assert.deepEqual(seen[3], ['/api/web/v1/' + embedded, 'GET'])
  await assert.rejects(request(full), limited)
  assert.equal(historyWaitSeconds(), 0)
})
