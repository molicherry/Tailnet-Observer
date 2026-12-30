import { test } from 'node:test'
import assert from 'node:assert/strict'
import { pathPanel, pathHints, metric, probeDelta } from '../src/paths.ts'

const peer = 'a'.repeat(32), relay = 'b'.repeat(32)
const at = '2026-01-01T00:00:00Z'
const slot = 'A'.repeat(16)
const links = { measured: true, rows: [{ name: 'studio', slot }] }
const report = {
  at, controls: { shields: false }, network: { state: 'Running' },
  transport: {
    devices: [{ key: peer, name: 'studio', online: true, slot }, { key: relay, name: 'home', online: true }],
    paths: [{ peer, mode: 'auto', relay, reason: 'better_relay', sent: 36, received: 22, updated: Date.parse(at) / 1000,
      direct: { sent: 8, replies: 0, loss_pct: 100 },
      relays: [{ id: relay, state: 'ready', quality: { sent: 8, replies: 8, rtt_ms: 10.4, jitter_ms: 2, loss_pct: 0 } }],
    }],
  },
}

test('private path view requires verified links, fresh complete samples and a matching relay', () => {
  assert.equal(pathPanel(report, links), report.transport)
  assert.equal(pathPanel(report, { measured: false }), undefined)
  for (const mutate of [
    r => { r.network.state = 'Stopped' }, r => { r.controls.shields = true },
    r => { r.transport.devices[0].name = 'other' }, r => { r.transport.devices[1].key = 'invalid' },
    r => { r.transport.devices[1].name = 'injected.example.invalid' },
    r => { r.transport.paths[0].relay = peer }, r => { r.transport.paths[0].mode = 'force' },
    r => { r.transport.paths[0].direct.rtt_ms = 0 }, r => { r.transport.paths[0].direct.loss_pct = 0 },
    r => { r.transport.paths[0].updated -= 40 }, r => { r.transport.paths[0].relays[0].state = 'probing' },
    r => { r.transport.paths[0].relays[0].quality.jitter_ms = NaN },
    r => { r.transport.paths[0].reason = 'unexpected error' },
    r => { r.transport.paths[0].relays.push(r.transport.paths[0].relays[0]) },
  ]) {
    const copy = structuredClone(report)
    mutate(copy)
    assert.equal(pathPanel(copy, links), undefined, mutate.toString())
  }
  assert.equal(metric(undefined), '—')
  assert.equal(metric(0, '%'), '0%')
  assert.equal(metric(.02), '<0.1 ms')
})

test('invalid drafts cannot suppress observed paths or introduce a device', () => {
  const current = structuredClone(report)
  current.transport.presets = { items: [{peer, mode: 'manual', relays: [relay]}], hidden: 0 }
  assert.equal(pathPanel(current,links).presets.items[0].peer, peer)
  for (const change of [
    t => { t.presets.hidden = 8 }, t => { t.presets.items.push(...t.presets.items) },
    t => { t.presets.items[0].mode = 'off' }, t => { t.presets.items[0].relays.push(relay) },
    t => { t.presets.items[0].relays = ['external'] }, t => { t.presets.items[0].relays = [peer] },
    t => { t.devices[1].online = false }, t => { t.presets.items[0] = null },
  ]) {
    const copy = structuredClone(current)
    change(copy.transport)
    const view = pathPanel(copy,links)
    assert.equal(view.presets, undefined)
    assert.equal(view.paths.length, 1)
  }
})

test('relay deltas match both windows and use points for timeout rate changes', () => {
  const p = structuredClone(report.transport.paths[0])
  p.hints = { direct:'1 次超时 · 115.0 分', relays:['达到候选门槛 · 14.4 分'], wait:0, target:0, votes:0, need:0 }
  p.direct = { sent:8, replies:7, rtt_ms:62, jitter_ms:1.5, loss_pct:12.5 }
  p.delta = {rounds:8, rtt_ms:-51.6, jitter_ms:0.5, loss_points:-12.5}
  assert.deepEqual(probeDelta(p).rows.map(r=>r.value), ['↓ 51.6 ms','↓ 12.5 个百分点','↑ 0.5 ms'])
  for (const change of [
    t => {delete t.hints}, t => {t.delta.rtt_ms = 51.6}, t => {t.delta.rounds = 6},
    t => {t.delta.jitter_ms = NaN}, t=>{delete t.relay}, t=>{delete t.direct.jitter_ms},
  ]) {
    const copy = structuredClone(p)
    change(copy)
    assert.equal(probeDelta(copy), undefined)
  }
})

test('decision notes require one current target and bounded auto-only confirmation', () => {
  const p = structuredClone(report.transport.paths[0])
  assert.equal(pathHints(p), undefined)
  delete p.relay
  p.reason = 'checking_relay'
  p.hints = { direct: '8 次超时 · 无有效回包', relays: ['达到候选门槛 · 14.4 分 · 连续确认 2/3 轮'],
    wait: 0, target: 1, votes: 2, need: 3 }
  assert.equal(pathHints(p), p.hints)
  for (const mutate of [
    t => { t.mode = 'manual' }, t => { t.hints.votes = 3 }, t => { t.hints.target = 0 },
    t => { t.hints.target = 2 }, t => { t.hints.wait = 18 },
    t => { t.hints.direct = 'unknown diagnostic' }, t => { t.hints.direct = '100.64.0.7' },
    t => { t.hints.relays = [] }, t => { t.hints.relays = [null] },
    t => { t.hints.relays = ['达到候选门槛 · 连续确认 1/3 轮'] },
  ]) {
    const copy = structuredClone(p)
    mutate(copy)
    assert.equal(pathHints(copy), undefined, mutate.toString())
  }
  p.reason = 'checking_direct'
  p.relay = relay
  p.hints = { direct: '25.2 分 · 连续确认 3/4 轮', relays: ['达到候选门槛 · 98.0 分'],
    wait: 0, target: 0, votes: 3, need: 4 }
  assert.equal(pathHints(p), p.hints)
  p.reason = 'holding'
  p.hints = { direct: '25.2 分', relays: ['达到候选门槛 · 98.0 分'], wait: 14, target: 0, votes: 0, need: 0 }
  assert.equal(pathHints(p), p.hints)
  p.hints.wait = 21
  assert.equal(pathHints(p), undefined)
})
