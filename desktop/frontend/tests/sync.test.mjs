import { test } from 'node:test'
import assert from 'node:assert/strict'
import { backgroundView, serviceLabels } from '../src/background.ts'
import { syncView } from '../src/sync.ts'

const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
const at = '2026-01-01T00:00:00Z'
const now = Date.parse(at) / 1000
const service = (state, more = {}) => backgroundView({
  state, revision, actions: Object.keys(serviceLabels),
  automatic: state !== 'absent' && state !== 'stopped', ...more,
}, at)
const idle = { revision, state: 'stopped', status: '未开启', action: 'monitor-start', info: '',
  renew: false, configure: true, active: false, startup: 'setup', waiting: false, recent: false,
  receipt: '', server: '未确认' }
const live = { ...idle, state: 'running', action: 'monitor-stop', active: true, approved: true, configure: false,
  startup: 'on', receipt: '12:00', recent: true, probing: false }
const verbs = s => s.options.map(o => o.action)

test('one consent path for a first use without forcing a specific sync lifetime on existing users', () => {
  const absent = service('absent')
  const first = syncView(idle, absent)
  assert.equal(first.firstUse, true)
  assert.equal(first.primary.action, 'background-enable')
  assert.equal(first.primary.checked, false)
  assert.match(first.behavior, /退出客户端后也会继续/)
  assert.deepEqual(verbs(first), ['monitor-configure', 'monitor-start'])
  for (const startup of ['ask', 'unavailable', 'on', 'off', undefined]) {
    const s = syncView({ ...idle, startup }, absent)
    assert.equal(s.primary.action, 'monitor-start')
    assert.equal(s.firstUse, false)
    assert.ok(verbs(s).includes('background-enable'))
  }
  assert.equal(syncView({ ...idle, startup: 'checking' }, absent).primary, undefined)
  for (const requires of ['core', 'unattended', 'unknown']) {
    const s = syncView(idle, service('absent', { requires }))
    assert.equal(s.primary.action, 'monitor-start')
    assert.doesNotMatch(s.behavior, /随 Windows 启动/)
    assert.ok(!verbs(s).includes('background-enable'))
  }
  assert.equal(syncView(idle, service('absent', { revision: 'Z'.repeat(26) })).primary, undefined)
  assert.equal(syncView(), undefined)
})

test('do not present approval or an old receipt as current delivery', () => {
  const pending = syncView(idle, service('pending'))
  assert.equal(pending.primary.action, 'background-compare')
  assert.equal(pending.recent, false)
  assert.equal(pending.waiting, true)
  assert.ok(!verbs(pending).some(a => a === 'monitor-start' || a === 'background-switch'))
  const queued = syncView({ ...live, approved: false, receipt: '', recent: false, startup: undefined,
    state: 'waiting', waiting: true, compare: false })
  assert.equal(queued.primary, undefined)
  assert.deepEqual(verbs(queued), ['monitor-stop'])
  const approved = syncView({ ...live, receipt: '', recent: false })
  assert.equal(approved.status, '已批准')
  assert.equal(approved.primary.action, 'monitor-stop')
  assert.equal(syncView({ ...live, recent: false }).status, '等待新数据')
  assert.equal(syncView(live).status, '同步中')
  for (const state of ['approved', 'reporting', 'retrying', 'buffering', 'unavailable']) {
    const s = syncView(idle, service(state, { lastAck: now - 91 }))
    assert.equal(s.recent, false)
    assert.notEqual(s.status, '同步中')
  }
  assert.equal(syncView(undefined, service('reporting', { lastAck: now - 31 })).recent, true)
})

test('no competing starts, transfers or old receipts offered for conflicting writers', () => {
  const swap = service('absent', { requires: 'foreground' })
  assert.ok(verbs(syncView(live, swap)).includes('background-switch'))
  for (const inactive of [{ probing: true }, { approved: false }]) {
    assert.ok(!verbs(syncView({ ...live, ...inactive }, swap)).includes('background-switch'))
  }
  assert.ok(!verbs(syncView(live, service('absent'))).includes('background-switch'))
  const clash = syncView(live, service('reporting', { lastAck: now }))
  assert.equal(clash.primary.action, 'monitor-stop')
  assert.equal(clash.recent, false)
  assert.equal(clash.receipt, '')
  assert.deepEqual(verbs(clash), [])
  assert.equal(syncView(idle, service('stopped')).primary.action, 'background-resume')
  assert.equal(syncView(live, service('stopped')).primary.action, 'monitor-stop')
  assert.equal(syncView(idle, service('unavailable')).primary, undefined)
  assert.equal(syncView({ ...idle, renew: true, startup: undefined }, service('absent')).primary.action, 'monitor-configure')
})
