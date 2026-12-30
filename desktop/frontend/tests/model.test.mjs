import { test } from 'node:test'
import assert from 'node:assert/strict'
import { controlView, monitorView, responseText, summarize } from '../src/model.ts'

const sample = {
  network: { state: 'Running', peers: 4, active: 2, expired: 1 },
  service: { state: 'running', location: 'separate' },
  platform: { native_arch: 'amd64', binary_arch: 'amd64', wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
}

test('independent service, network and signature states', () => {
  const view = summarize(sample)
  assert.equal(view.existing, true)
  assert.equal(view.connected, true)
  assert.equal(view.signed, true)
  assert.deepEqual(view.counts, [4, 2, 1])
  assert.equal(summarize({ ...sample, service: { state: 'stopped' } }).connected, false)
  assert.equal(summarize({ ...sample, platform: { ...sample.platform, wintun_signature: 'revocation_unknown' } }).signed, false)
  assert.equal(summarize({ ...sample, platform: { ...sample.platform, wintun_0_14_1_sha256: 'mismatch' } }).signed, false)
})

test('missing, stale, contradictory and invalid counts are never reported as zero', () => {
  assert.deepEqual(summarize().counts, [null, null, null])
  for (const change of [{ active: -1 }, { peers: 1 }, { expired: null }, { state: 'NeedsLogin' }, { state: 'expired' }]) {
    assert.deepEqual(summarize({ ...sample, network: { ...sample.network, ...change } }).counts, [null, null, null])
  }
  assert.deepEqual(summarize({ ...sample, network: { ...sample.network, active: 0 } }).counts, [4, 0, 1])
  assert.equal(summarize({ ...sample, network: { state: 'constructor' } }).network, '未知')
})

test('device presence is an optional partition, independent of traffic', () => {
  const withCounts = { ...sample.network, online: 3, offline: 0, active: 0 }
  const presence = (extra) => summarize({ ...sample, network: { ...withCounts, ...extra } }).presence
  assert.deepEqual(presence({}), [3, 0, 1])
  assert.deepEqual(presence({ online: 0, offline: 3, active: 2 }), [0, 3, 1])
  assert.deepEqual(presence({ peers: 0, online: 0, expired: 0 }), [0, 0, 0])
  assert.equal(summarize(sample).presence, null)
  for (const change of [{ offline: null }, { online: '3' }, { online: 1 }, { online: 1.5, offline: 1.5 },
    { offline: -1, online: 4 }, { state: 'Stopped' }, { active: 4 }, { expired: 0 }]) {
    assert.equal(presence(change), null)
  }
})

test('the action list only accepts the installed core and consistent settings', () => {
  const report = { ...sample, platform: { ...sample.platform, windows_10_11_x64_target: true },
    service: { state: 'running', location: 'adjacent' },
    controls: { revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', actions: ['disconnect', 'dns-on', 'routes-off'],
      dns: false, routes: true, unattended: false, usingExit: false, advertising: false } }
  assert.equal(controlView(report).primary.action, 'disconnect')
  assert.deepEqual(controlView(report).switches.map(s => s.action), ['dns-on', 'routes-off'])
  for (const patch of [
    { actions: ['connect'] }, { actions: ['disconnect', 'connect'] }, { actions: ['disconnect', 'dns-off'] },
    { actions: ['disconnect', 'exit-clear'] }, { revision: 'invalid' }, { dns: 'true' },
    { actions: ['disconnect', 'disconnect'] }, { actions: ['disconnect', 'unknown'] },
    { actions: ['disconnect', 'advertise-on'], usingExit: true },
    { actions: ['disconnect', 'exit-choose'], advertising: true },
  ]) assert.equal(controlView({ ...report, controls: { ...report.controls, ...patch } }), undefined)
  for (const patch of [
    { platform: { ...report.platform, wintun_signature: 'revocation_unknown' } },
    { platform: { ...report.platform, windows_10_11_x64_target: false } },
    { service: { state: 'running', location: 'unknown' } }, { service: sample.service },
    { network: { state: 'expired' } },
  ]) assert.equal(controlView({ ...report, ...patch }), undefined)
  assert.equal(controlView({ ...report, network: { state: 'Stopped' }, controls: { ...report.controls, actions: ['connect'] } }).primary.action, 'connect')
  for (const result of ['wrong', 'toString', '__proto__', null, { raw: 'private' }]) assert.match(responseText(result), /^未能确认/)
})

test('Server Desktop Experience shares controls only with a verified adjacent core', () => {
  const platform = { ...sample.platform, windows_10_11_x64_target: false, windows_server_x64_target: true, windows_build: 26100 }
  const report = { ...sample, platform, service: { state: 'running', location: 'adjacent' },
    versions: { desktop: 'v0.0.0-dev', base: '1.106.6', core: '1.106.6', kind: 'observer-dev' },
    controls: { revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', actions: ['disconnect'],
      dns: false, routes: true, unattended: false, usingExit: false, advertising: false } }
  for (const [build, release] of [[20348, '2022'], [26100, '2025']]) {
    const host = { ...report, platform: { ...platform, windows_build: build } }
    assert.equal(summarize(host).system, 'Windows Server ' + release + ' · ' + build)
    assert.equal(summarize(host).upgrade, '开发版不支持升级')
    assert.equal(controlView(host).primary.action, 'disconnect')
  }
  const stock = { ...report, service: sample.service }
  assert.equal(summarize(stock).upgrade, '需单独迁移')
  assert.equal(controlView(stock), undefined)
  for (const patch of [{ windows_10_11_x64_target: true }, { windows_build: 17763 },
    { native_arch: 'arm64' }, { binary_arch: 'arm64' }, { windows_server_x64_target: false },
    { windows_server_x64_target: 'true' }, { wintun_signature: 'not_checked' }]) {
    assert.equal(controlView({ ...report, platform: { ...platform, ...patch } }), undefined)
  }
  assert.equal(summarize({ ...sample, platform: { ...sample.platform, windows_10_11_x64_target: true, windows_build: 26100 } }).system, 'Windows · 26100')
})

test('path counts must describe exactly the active set of the current network', () => {
  const paths = { direct4: 1, direct6: 0, peerRelay: 0, unknown: 1 }
  const withPaths = (values, patch = {}) => ({ ...sample, network: { ...sample.network, paths: values, ...patch } })
  assert.deepEqual(summarize(withPaths(paths)).paths, [1, 0, 0, 1])
  assert.equal(summarize(sample).paths, null)
  for (const bad of [{ direct4: -1 }, { direct6: 0.5 }, { unknown: '1' }, { unknown: 0 }, { peerRelay: 2 }, { unknown: null }]) {
    assert.equal(summarize(withPaths({ ...paths, ...bad })).paths, null)
  }
  for (const bad of [{ state: 'expired' }, { peers: null }, { expired: 3 }, { active: null }]) {
    assert.equal(summarize(withPaths(paths, bad)).paths, null)
  }
  const idle = withPaths({ direct4: 0, direct6: 0, peerRelay: 0, unknown: 0 }, { active: 0 })
  assert.deepEqual(summarize(idle).paths, [0, 0, 0, 0])
  assert.equal(summarize({ ...withPaths(paths), service: { state: 'missing' } }).paths, null)
})

test('monitor starts only on managed service, stops independently, and stays honest about evidence', () => {
  const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
  const control = { revision, actions: ['disconnect'], dns: false, routes: false, unattended: false,
    usingExit: false, advertising: false }
  const verified = {
    ...sample, at: '2026-12-02T00:00:00Z', platform: { ...sample.platform, windows_10_11_x64_target: true },
    service: { state: 'running', location: 'adjacent' }, controls: control,
  }
  const start = { state: 'stopped', registration: 'unknown', action: 'monitor-start', revision }
  const receipt = '2026-12-01T00:00:00Z'
  const active = { state: 'running', registration: 'approved', action: 'monitor-stop', revision, receipt }
  const receiptVersion = (v, changes = {}) => monitorView({ ...verified, monitor: { ...active, serverVersion: v, ...changes } }).server
  assert.equal(receiptVersion('24e'), '24e · 上次回执')
  assert.equal(receiptVersion('24e', { receipt:verified.at }), '24e')
  assert.equal(receiptVersion('24e', { receipt:undefined }), '未确认')
  assert.equal(receiptVersion('24e', { registration:'rejected' }), '未确认')
  assert.equal(receiptVersion('24e', { receipt:verified.at, state:'paused' }), '未确认')
  assert.equal(receiptVersion('24e', { receipt:'2026-12-03T00:00:00Z' }), '未确认')
  assert.equal(receiptVersion('v1.8.0+lab'), '回执未提供')
  assert.equal(monitorView({ ...verified, monitor: start }).label, '开启同步')
  assert.equal(monitorView({ ...sample, monitor: start }), undefined)
  assert.equal(monitorView({ ...verified, monitor: { ...start, revision: 'other' } }), undefined)
  assert.equal(monitorView({ ...verified, monitor: { ...start, action: 'disconnect' } }), undefined)
  const view = changes => monitorView({ ...verified, monitor: { ...active, ...changes } })
  for (const startup of ['ask', 'on', 'off', 'checking', 'unavailable']) {
    assert.equal(view({ startup }).startup, startup)
    assert.equal(monitorView({ ...verified, monitor: { ...start, startup } }).startup, startup)
  }
  const introduction = { ...start, startup: 'setup', configure: true }
  assert.equal(monitorView({ ...verified, monitor: introduction }).startup, 'setup')
  assert.equal(monitorView({ ...verified, monitor: { ...introduction, configure: false } }).startup, undefined)
  for (const change of [
    { state: 'waiting', registration: 'pending' }, { state: 'detached' }, { state: 'starting' },
    { state: 'paused', registration: 'rejected' }, { state: 'buffering' }, { registration: 'unknown' },
    { startup: 'setup' }, { startup: 'malformed-value' }, { startup: 'toString' },
    { revision: 'ZZZZZZZZZZZZZZZZZZZZZZZZZZ' },
  ]) assert.equal(view({ startup: 'ask', ...change })?.startup, undefined)
  assert.equal(monitorView({ ...verified, monitor: { ...start, state: 'expired', startup: 'on' } }).startup, undefined)
  assert.equal(view({}).label, '暂停同步')
  assert.ok(view({}).receipt)
  assert.equal(view({ receipt: '2027-11-11T00:00:00Z' }).receipt, '')
  assert.equal(view({ receipt: 'unexpected' }).receipt, '')
  assert.equal(view({ state: 'waiting', registration: 'pending' }).registration, '等待批准')
  assert.equal(view({ state: 'waiting', registration: 'pending' }).receipt, '')
  assert.equal(view({ state: 'buffering' }).registration, '未核验')
  assert.equal(view({ state: 'paused', registration: 'rejected' }).registration, '已拒绝')
  assert.equal(view({ state: 'detached' }).receipt, '')
  assert.equal(view({ state: 'detached' }).registration, '未核验')
  assert.equal(view({ registration: 'private' }).status, '状态未核验')
  assert.equal(view({ state: 'toString' }), undefined)
})

test('local version and service startup do not authorize upgrades or assume unattended access', () => {
  const versions = { desktop: 'v0.0.0-dev', base: '1.106.6', core: '1.106.6', kind: 'observer-dev' }
  const platform = { ...sample.platform, windows_10_11_x64_target: true }
  const service = { state: 'running', location: 'adjacent', startup: 'automatic' }
  const report = { ...sample, versions, platform, service }
  const check = (v, s, p = {}) => summarize({
    ...report, versions: { ...versions, ...v }, service: { ...service, ...s }, platform: { ...platform, ...p },
  })
  assert.equal(check().core, '1.106.6 · Full 开发版')
  assert.equal(check().desktop, 'v0.0.0-dev')
  assert.equal(check().startup, '自动')
  assert.equal(check().upgrade, '开发版不支持升级')
  assert.equal(controlView(report), undefined)
  assert.equal(check({}, { startup: 'delayed' }).startup, '自动（延迟启动）')
  assert.equal(check({}, { startup: 'disabled' }).startup, '已禁用')
  assert.equal(check({}, { startup: 'manual' }).startup, '手动')
  assert.equal(check({}, { startup: 'constructor' }).startup, '未知')
  assert.equal(check({}, { state: 'stopped' }).core, '未知')
  assert.equal(check({}, { state: 'missing' }).startup, '不适用')
  assert.equal(check({}, { state: 'missing' }).upgrade, '未安装本机服务')
  assert.equal(check({}, { location: 'separate' }).upgrade, '需单独迁移')
  assert.equal(check({}, { location: 'unknown' }).upgrade, '未核验')
  assert.equal(check({}, {}, { windows_10_11_x64_target: false }).upgrade, '不在支持范围')
  assert.equal(check({ kind: 'unstamped' }).core, '1.106.6 · 标识不完整')
  assert.equal(check({ kind: 'unstamped' }).upgrade, '需核对构建来源')
  assert.equal(check({ kind: 'reported' }).upgrade, '需核对构建来源')
  assert.equal(check({ kind: 'reported', core: '1.108.0' }).upgrade, '核心版本不一致')
  for (const bad of [{ kind: 'private' }, { base: 'private' }, { desktop: 'private' }, { core: '1.106.04' },
    { core: '1.106.6-private' }, { core: '1.104.4' }, { core: '1.104.4', kind: 'unstamped' },
    { kind: 'reported', core: '1.106.6\nprivate' }, { core: ['1.106.6'] }]) {
    const view = check(bad)
    assert.equal(view.core, '未知')
    assert.equal(view.upgrade, '未核验')
    assert.ok(!JSON.stringify(view).includes('private'))
  }
})
