import { test } from 'node:test'
import assert from 'node:assert/strict'
import { echoView, connectionView, rate, bytes } from '../src/links.ts'
import { controlView, responseText, summarize } from '../src/model.ts'

function report() {
  return {
    at: '2026-12-01T00:01:00Z',
    network: { state: 'Running', peers: 2, active: 1, expired: 1, paths: { direct4: 0, direct6: 0, unknown: 0, peerRelay: 0, derp: 1 } },
    service: { state: 'running', location: 'companion' },
    platform: { windows_10_11_x64_target: true, native_arch: 'amd64', binary_arch: 'amd64', wintun_0_14_1_sha256: 'match', wintun_signature: 'verified_cached' },
    controls: { actions: ['disconnect', 'logout', 'account-switch', 'file-send', 'file-receive', 'drive-list', 'drive-start', 'drive-unshare', 'drive-share'],
      revision: 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', dns: false, routes: true, usingExit: false, advertising: false, unattended: true },
    connections: { measured: true, seconds: 30, rows: [
      { slot: 'AAAAAAAAAAAAAAAA', name: 'laptop', active: true, online: true, path: 'derp', bytes: { sent: 300, received: 20 }, delta: { sent: 200, received: 0 },
        transfers: [{ path: 'direct_ipv4', bytes: { sent: 200, received: 0 } }], handshake: '2026-12-01T00:00:58Z' },
    ] },
  }
}

test('only the authenticated view can display labels and current paths with comparable traffic samples', () => {
  const state = report()
  assert.equal(connectionView(state, false), undefined)
  assert.deepEqual(connectionView(state, true), state.connections)
  assert.deepEqual(summarize(state).paths, [0, 0, 0, 0, 1])
  for (const edit of [
    r => { r.name = 'name.example.invalid' }, r => { r.name = 'n\u202eext' }, r => { r.name = '192.0.2.1' },
    r => { r.slot = 'invalid' }, r => { delete r.slot }, r => { r.active = false }, r => { r.path = 'via-derp' }, r => { r.handshake = '2026-12-01T00:01:01Z' },
    r => { r.delta.sent++ }, r => { r.bytes.received = Number.MAX_SAFE_INTEGER + 1 }, r => { r.bytes.sent = -1 },
    r => { r.transfers[0].path = 'unknown' }, r => { r.transfers[0].bytes.received = 1 },
    r => { r.transfers.push(r.transfers[0]) }, r => { delete r.delta }, r => { delete r.bytes },
  ]) {
    const v = report()
    edit(v.connections.rows[0])
    assert.equal(connectionView(v, true), undefined)
  }
  for (const bad of [0, 0.6, 76, Infinity, '30', NaN, undefined]) {
    const state = report()
    state.connections.seconds = bad
    assert.equal(connectionView(state, true), undefined)
  }
  const v = report()
  v.connections.measured = false
  assert.equal(connectionView(v, true), undefined)
  v.network.paths.derp++
  assert.equal(summarize(v).paths, null)
  assert.equal(bytes(0), '0 B')
  assert.equal(bytes(1024), '1 KiB')
  assert.equal(rate(1, 30), '<1 B/s')
  assert.equal(rate(0, 30), '0 B/s')
  assert.equal(rate(undefined, 30), '—')
  assert.equal(rate(99), '—')
})

test('tool actions are a closed set, disabled on partial or inconsistent capabilities', () => {
  const v = report()
  const c = controlView(v)
  assert.ok(c.accounts && c.files && c.drive)
  for (const action of ['logout', 'account-switch', 'file-receive', 'drive-list', 'drive-start', 'drive-unshare']) {
    const v = report()
    v.controls.actions = v.controls.actions.filter(a => a !== action)
    assert.equal(controlView(v), undefined)
  }
  for (const action of ['profile-login', 'file-send', 'drive-stop', 'drive-all']) {
    const v = report()
    v.controls.actions.push(action)
    assert.equal(controlView(v), undefined)
  }
  v.controls.sharing = 2
  assert.equal(controlView(v), undefined)
  v.controls.actions.push('drive-stop')
  assert.equal(controlView(v).sharing, 2)
  v.network.state = 'Stopped'
  v.controls.actions[0] = 'connect'
  assert.equal(controlView(v), undefined)
  assert.doesNotMatch(responseText('probe-picker'), /取消/)
  assert.doesNotMatch(responseText('probe-skipped'), /失败/)
  assert.doesNotMatch(responseText('illustrative-sensitive-data'), /sensitive/)
})

test('local echo preview rejects mismatched grants and shows a loss denominator only for valid probes', () => {
  const d = report()
  const rows = [
    { at: '2026-11-30T23:45:00Z', outcome: 'unavailable' },
    { at: '2026-11-30T23:50:00Z', outcome: 'canceled' },
    { at: '2026-11-30T23:55:00Z', outcome: 'received', rttMs: .004 },
    { at: '2026-12-01T00:00:00Z', outcome: 'timeout' },
  ]
  const m = d.monitor = { registration: 'approved', state: 'running', action: 'monitor-stop', probing: true,
    canPassive: true, revision: d.controls.revision, samples: rows.slice(0, 2) }
  assert.equal(echoView(d).loss, '暂无有效样本')
  m.samples = rows.slice(0, 3)
  assert.equal(echoView(d).loss, '0%')
  assert.equal(echoView(d).last.value, '<0.1 ms')
  m.samples = rows
  const v = echoView(d)
  assert.equal(v.loss, '50%')
  assert.deepEqual([v.valid, v.timeouts, v.canceled, v.unavailable, v.received], [2,1,1,1,1])
  assert.equal(v.last.value, '超时')
  for (const wrong of [{canPassive:false}, {probing:false}, {revision:'OTHER'}, {registration:'rejected'}, {state:'paused'}]) {
    assert.equal(echoView({...d,monitor:{...m,...wrong}}),undefined)
  }
  const good = rows[2]
  for (const bad of [null, {}, {...good, at:'2025-01-01T00:00:00Z'}, {...good, at:'2027-01-01T00:00:00Z'},
    {...good, outcome:'timeout'}, {...good, outcome:'error'}, {...good, rttMs:0}, {...good, rttMs:undefined}, {...good, rttMs:NaN}, {...good,rttMs:3001}]) {
    m.samples = [bad]
    assert.equal(echoView(d),undefined)
  }
  m.samples = [good,good]
  assert.equal(echoView(d),undefined)
  m.samples = Array.from({length:13}, (_,i)=>({...good,at:new Date(Date.parse(good.at)+i*1000).toISOString()}))
  assert.equal(echoView(d),undefined)
})
