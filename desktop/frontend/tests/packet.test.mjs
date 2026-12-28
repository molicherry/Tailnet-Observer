import { test } from 'node:test'
import assert from 'node:assert/strict'
import { packetPanel, packetReading, packetTime } from '../src/packet.ts'

const key = 'd'.repeat(32)
const revision = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
const at = '2026-12-01T00:00:00Z'
const ended = Date.parse(at)
const input = {
  at, network: { state: 'Running' }, controls: { dns: true, revision },
  monitor: { registration: 'approved', state: 'running', action: 'monitor-stop', revision },
  packet: { dns: true, devices: [{ key, name: 'studio' }], last: key, result: {
    method: 'icmp4_df_1', status: 'complete', selected: 'direct_ipv4', started: ended - 1910, ended,
    echoes: [{ bytes: 44, outcome: 'reply', rttUs: 380 }, { bytes: 1228, outcome: 'timeout' },
      { bytes: 44, outcome: 'reply', rttUs: 12033 }],
    dns: { status: 'resolved', ipv4: 'fake', ipv6: 'missing' },
  } },
}

test('packet diagnostics bind one verified observation, monitor and peer', () => {
  assert.equal(packetPanel(input, revision), input.packet)
  assert.equal(packetPanel(input, 'stale'), undefined)
  assert.equal(packetPanel(undefined, revision), undefined)
  for (const change of [
    x => { x.at = 'expired' }, x => { x.network.state = 'Stopped' }, x => { delete x.monitor },
    x => { x.monitor.state = 'paused' }, x => { x.monitor.registration = 'pending' },
    x => { x.monitor.revision = 'other' }, x => { x.controls.dns = false },
    x => { x.packet.devices[0].name = 'bad.invalid' }, x => { x.packet.devices[0].key = 'bad' },
    x => { x.packet.devices.push({ key: 'b'.repeat(32), name: 'STUDIO' }) },
    x => { x.packet.devices[0].ip = 'private' }, x => { x.packet.last = 'a'.repeat(32) },
    x => { x.packet.result.method = 'other' }, x => { x.packet.result.selected = 'toString' },
    x => { x.packet.result.ended++ }, x => { x.packet.result.started -= 30000 },
    x => { x.at = new Date(ended + 300000).toISOString() },
    x => { x.packet.result.echoes[0].rttUs = 0 }, x => { x.packet.result.echoes[1].bytes = 1400 },
    x => { x.packet.result.echoes[1].rttUs = 10 }, x => { x.packet.result.echoes[0].rttUs = 1920000 },
    x => { x.packet.result.echoes[2].debug = 'hidden' }, x => { x.packet.result.echoes.pop() },
    x => { x.packet.result.dns.status = 'skipped' }, x => { x.packet.result.dns.ipv6 = 'fake' },
    x => { x.packet.result.dns.ipv4 = 'missing' }, x => { x.packet.result.dns.ipv6 = 'toString' },
    x => { x.packet.result.dns.hostname = 'not-allowed.invalid' },
  ]) {
    const v = structuredClone(input)
    change(v)
    assert.equal(packetPanel(v, revision), undefined, change.toString())
  }
})

test('size clue requires two control replies and no path change, DNS clue requires IP evidence', () => {
  const r = structuredClone(input.packet.result)
  const s = packetReading(r)
  assert.ok(s.dnsClue && s.sizeClue)
  assert.equal(s.replies, 2)
  assert.equal(packetTime(r.echoes[0]), '380 μs')
  assert.equal(packetTime(r.echoes[2]), '12.03 ms')
  assert.equal(packetTime(r.echoes[1]), '等待超时')
  r.selected = 'unknown'
  assert.equal(packetReading(r).sizeClue, false)
  r.selected = 'derp'
  r.echoes[1].outcome = 'too_big'
  assert.equal(packetReading(r).sizeClue, false)
  assert.match(packetTime(r.echoes[1]), /过大/)
  for (const family of ['match', 'mixed']) {
    r.dns.ipv6 = family
    assert.equal(packetReading(r).dnsClue, false)
  }
  r.dns.ipv6 = 'missing'
  r.echoes = r.echoes.map(({ bytes }) => ({ bytes, outcome: 'timeout' }))
  assert.equal(packetReading(r).dnsClue, false)
  assert.equal(packetReading(r).sizeClue, false)
})
