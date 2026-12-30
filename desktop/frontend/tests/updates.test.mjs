import { test } from 'node:test'
import assert from 'node:assert/strict'
import { updateView } from '../src/updates.ts'

const state = { revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', phase: 'available', channel: 'preview', latest: '25j', automatic: false, bytes: 1048576 }
test('update buttons require an observed, coherent release channel state', () => {
  assert.equal(updateView({ phase: 'offline' }).offline, true)
  assert.equal(updateView({ phase: 'local-error' }).offline, true)
  for (const invalid of [{ revision: '' }, { latest: 'v1.2.3' }, { latest: '25j/extra' }, { channel: 'beta' },
    { channel: 'constructor' }, { channel: 'stable', latest: 'v1.0.0-beta.1' }, { phase: '__proto__' }, { bytes: 0 },
    { bytes: 268500993 }, { received: 1048577 }, { received: '1' }, { automatic: 1 }]) {
    assert.equal(updateView({ ...state, ...invalid }), undefined)
  }
  for (const [channel, latest] of [['stable', 'v1.0.1'], ['beta','v1.0.1-beta.2'], ['preview', '25z']]) {
    const v = updateView({ ...state, channel, latest })
    assert.ok(v.download && !v.open && !v.busy && !v.automatic)
    assert.equal(v.size, '1.0 MiB')
  }
  const progress = updateView({ ...state, phase:'downloading', received: 1048575 })
  assert.ok(progress.canCancel && progress.busy && !progress.download && !progress.open)
  assert.equal(progress.percent, 99)
  for (const phase of ['ready','checking','opening','opened','rejected','expired','unreachable','cancelled','local-error']) {
    const v = updateView({ ...state, phase, checked: 2000 }, '1970-01-01T00:00:00Z')
    assert.ok(v && !v.download && !v.current && !v.checked)
    assert.equal(v.open, phase === 'ready')
    if (phase === 'rejected') assert.equal(v.latest, '')
  }
})
