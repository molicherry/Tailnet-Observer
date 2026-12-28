import { test } from 'node:test'
import assert from 'node:assert/strict'
import { describeNetwork } from '../src/environment.ts'

const obs = { at: '2026-11-30T23:45:00.000000001Z', udp4: 'reply', regions4: 3, udp6: 'no-reply', regions6: 0,
  mapping: 'unchanged', upnp: 'unseen', pmp: 'unknown', pcp: 'detected' }
const report = { at: '2026-12-01T00:00:00Z', network: { state: 'Running' }, environment: obs }

test('cached STUN evidence retains separate families and expires at exactly fifteen minutes', () => {
  const current = describeNetwork(report)
  assert.deepEqual(current.families.map(f => [f.ip, f.label, f.detail]),
    [['IPv4', '收到回应', '3 个区域'], ['IPv6', '未见回应', '已尝试发送']])
  assert.equal(current.mapping, '本次未见变化')
  assert.deepEqual(current.protocols.map(p => p.result), ['本次未发现', '未知', '发现'])
  const n = { ...obs, udp4: 'unknown', regions4: 0, udp6: 'reply', regions6: 1, mapping: 'unknown' }
  const v6 = describeNetwork({ ...report, environment: n })
  assert.equal(v6.families[0].label, '缺少证据')
  assert.equal(v6.families[1].label, '收到回应')
  assert.equal(v6.mapping, '缺少证据')
  assert.equal(describeNetwork({ ...report, at: '2026-12-01T00:00:00.000000001Z' }), undefined)
  assert.equal(describeNetwork({ ...report, at: '2026-11-30T23:45:00Z' }), undefined)
  assert.equal(describeNetwork({ ...report, network: { state: 'Stopped' } }), undefined)
  assert.equal(describeNetwork({ ...report, environment: undefined }), undefined)
})

test('cached network refuses malformed evidence or host-specific data', () => {
  for (const patch of [
    { at: '2026-11-31T23:50:00Z' }, { at: '2026-11-30T23:50:00+00:00' }, { pmp: 'constructor' }, { pcp: ['unseen'] },
    { upnp: '__proto__' }, { upnp: null }, { udp4: 'unknown' }, { udp6: 'reply' }, { udp6: undefined },
    { udp4: 'no-reply', regions4: 0 }, { mapping: 'always' }, { mapping: ['varies'] },
    { regions6: -1 }, { regions4: 0 }, { regions4: 65536 }, { regions4: 0.1 }, { ip: 'private-field' },
  ]) assert.equal(describeNetwork({ ...report, environment: { ...obs, ...patch } }), undefined)
})
