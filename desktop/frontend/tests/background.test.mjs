import { test } from 'node:test'
import assert from 'node:assert/strict'
import { backgroundView, serviceLabels } from '../src/background.ts'

const base = { state: 'pending', revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', automatic: true, actions: Object.keys(serviceLabels) }
const at = '2026-01-01T00:00:00Z'
const now = Date.parse(at) / 1000
test('the background service cannot present an old or unconfirmed receipt as live', () => {
  for (const ack of [undefined, null, now - 91, now + 1, '' + now, NaN, -1]) {
    const v = backgroundView({ ...base, state: 'reporting', lastAck: ack }, at)
    assert.equal(v.reporting, false)
    assert.equal(v.status, '回执待复核')
  }
  const v = backgroundView({ ...base, state: 'reporting', lastAck: now - 89 }, at)
  assert.equal(v.reporting, true)
  assert.ok(v.receipt)
  assert.equal(backgroundView({ ...base, lastAck: now }, at).receipt, '')
  assert.equal(backgroundView({ ...base, state: 'stale', lastAck: now }, at).reporting, false)
})
test('preflight retries distinguish the core, read channel and receiver from an approval', () => {
  for (const [state, status] of [['checking-core', '核验本机核心'], ['checking-feed', '读取本机状态'], ['checking-receiver', '核验接收端']]) {
    const view = backgroundView({ ...base, state, retrySeconds: 120, lastAck: now - 2 }, at)
    assert.equal(view.status, status)
    assert.equal(view.pending, false)
    assert.equal(view.reporting, false)
    assert.ok(view.receipt)
    assert.equal(view.delay, 120)
    assert.match(view.info, /当前无需审批/)
    assert.deepEqual(view.actions, ['background-pause', 'background-remove', 'background-server'])
    assert.equal(backgroundView({ ...base, state }, at).receipt, '')
  }
})

test('background controls are limited to fixed verbs valid for each service state', () => {
  assert.deepEqual(backgroundView(base).actions, ['background-compare', 'background-pause', 'background-remove', 'background-server'])
  assert.deepEqual(backgroundView({ ...base, state: 'absent', automatic: false }).actions, ['background-enable'])
  assert.deepEqual(backgroundView({ ...base, state: 'rejected' }).actions, ['background-remove', 'background-server'])
  assert.deepEqual(backgroundView({ ...base, state: 'unavailable' }).actions, [])
  assert.deepEqual(backgroundView({ ...base, state: 'stopped', automatic: false }).actions, ['background-resume', 'background-remove', 'background-server'])
  assert.deepEqual(backgroundView({ ...base, actions: ['arbitrary', 'constructor', 'background-enable'] }).actions, [])
  assert.equal(backgroundView({ ...base, state: 'retrying', retrySeconds: 120 }).delay, 120)
  assert.equal(backgroundView({ ...base, state: 'retrying', retrySeconds: 121 }).delay, 0)
  for (const other of [{ revision: '' }, { state: '__proto__' }, { automatic: 'true' }, { actions: null }]) assert.equal(backgroundView({ ...base, ...other }), undefined)
})
test('an incompatible core or disabled unattended mode cannot open the service confirmation', () => {
  for (const [requires, status] of [['core', '需更新核心'], ['unattended', '需开启无人值守'],
    ['foreground', '请核对同步状态'], ['offline', '等待连接'], ['__proto__', '等待核对'], [null, '等待核对']]) {
    const view = backgroundView({ ...base, state: 'absent', automatic: false, requires })
    assert.deepEqual(view.actions, requires === 'foreground' ? ['background-switch'] : [])
    assert.ok(!view.actions.includes('background-enable'))
    assert.equal(view.status, status)
    assert.equal(view.installed, false)
  }
  assert.ok(backgroundView({ ...base, requires: 'core' }).actions.includes('background-pause'))
})
