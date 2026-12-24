import { probeTrend, trendText, utcNanos } from '../../../ui/measurement.ts'
import { validPassive, type PassiveQuality } from '../../../ui/passive.ts'
import { transition, type Change } from '../../../ui/transition.ts'
import type { Report } from './model'

export const pathNames = {
  direct_ipv4: 'IPv4 直连', direct_ipv6: 'IPv6 直连', peer_relay: '设备中继', derp: 'DERP 中继', unknown: '路径未确认',
}
export type Path = keyof typeof pathNames
export interface Traffic { sent: number; received: number }
interface Subtotal {
  peers: number
  bytes?: Traffic
  packets?: Traffic
}
export interface Row {
  slot: string
  measurement?: 1 | 2
  passive?: PassiveQuality
  name: string
  active: boolean
  online: boolean
  exit?: boolean
  path: Path
  handshake?: string
  lastSend?: string
  bytes?: Traffic
  delta?: Traffic
  packets?: Traffic
  changes?: { at: string; from: Path; to: Path }[]
  transfers?: { path: Path; bytes: Traffic }[]
}
export interface Connections {
  rows: Row[]
  measured: boolean
  seconds?: number
  more?: number
  unlisted?: Subtotal
  measuring?: string
  secondMeasuring?: string
}

interface LinkEvent {
  slot: string
  label: string
  at: string
  stamp: bigint
  kind: Change
  from: Path
  to: Path
  repeats: number
}

// Rebuild from this snapshot only. Labels may collide or change between
// inspections and a disappearing peer must not leave any cached evidence.
export function recentLinkEvents(items: readonly { row: Row; label: string }[], asOf: string) {
  const end = utcNanos(asOf)
  if (end === undefined) return []
  const records = new Map<string, LinkEvent>()
  for (const { row, label } of items) {
    for (const { at, from, to } of row.changes ?? []) {
      const stamp = utcNanos(at)
      const kind = transition(from, to)
      if (!kind || from === 'unknown' || to === 'unknown' || stamp === undefined ||
          stamp > end || end - stamp > 900_000_000_000n) continue
      const key = [row.slot, stamp, from, to].join('/')
      const previous = records.get(key)
      if (previous) previous.repeats++
      else records.set(key, { slot: row.slot, at, label, stamp, from, to, kind, repeats: 1 })
    }
  }
  return [...records.values()].sort((a, b) => a.stamp === b.stamp ? 0 : a.stamp > b.stamp ? -1 : 1)
}

const count = (n: unknown): n is number => typeof n === 'number' && Number.isSafeInteger(n) && n >= 0
const numbers = (v?: Traffic): v is Traffic => !!v && count(v.sent) && count(v.received)
const label = (s: unknown) => typeof s === 'string' && /^[a-z0-9][a-z0-9_-]{0,62}$/i.test(s) && !/^tskey-/i.test(s)

// Never retain a name across an account change or include it in exports.
export function machineLabel(report: Report | undefined, verified: boolean) {
  const name = report?.localName
  return verified && report && ['Running', 'Stopped', 'expired'].includes(report.network.state) &&
    typeof name === 'string' && label(name) && !/tskey-/i.test(name) ? name : '本机'
}
const path = (s: unknown): s is Path => typeof s === 'string' && Object.hasOwn(pathNames, s)

function date(s: unknown, at: number) {
  return s === undefined || typeof s === 'string' && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z$/.test(s)
    && Date.parse(s) >= 0 && Date.parse(s) <= at
}

function validRow(row: Row, v: Connections, at: number) {
  if (!row || typeof row.slot !== 'string' || !/^[A-Z2-7]{16}$/.test(row.slot) || row.name !== '' && !label(row.name) || !path(row.path) || typeof row.active !== 'boolean' ||
      typeof row.online !== 'boolean' || (row.exit !== undefined && typeof row.exit !== 'boolean') ||
      (!row.active && row.path !== 'unknown') || !date(row.handshake, at) || !date(row.lastSend, at)) return false
  if (row.bytes !== undefined && (!v.measured || !numbers(row.bytes))) return false
  if (row.changes !== undefined && (!v.measured || !Array.isArray(row.changes) || row.changes.length > 3 ||
      !row.changes.every(e => e && typeof e.at === 'string' && date(e.at, at) && path(e.from) && path(e.to)
        && e.from !== e.to && e.from !== 'unknown' && e.to !== 'unknown'))) return false
  if (row.passive !== undefined && (!row.delta || !v.seconds || v.seconds >= 60 || !validPassive(row.passive))) return false
  if (row.delta === undefined) return row.transfers === undefined && row.packets === undefined
  if (row.packets !== undefined && !numbers(row.packets)) return false
  if (!v.seconds || !row.bytes || !numbers(row.delta) ||
      row.delta.sent > row.bytes.sent || row.delta.received > row.bytes.received) return false
  const parts = row.transfers === undefined ? [] : row.transfers
  if (!Array.isArray(parts) || parts.length > 4) return false
  const seen = new Set()
  let sent = 0, received = 0
  for (const part of parts) {
    if (!part || !path(part.path) || part.path === 'unknown' || seen.has(part.path) ||
        !numbers(part.bytes) || !(part.bytes.sent || part.bytes.received)) return false
    seen.add(part.path)
    sent += part.bytes.sent
    received += part.bytes.received
  }
  return row.delta.sent === sent && row.delta.received === received
}

function validUnlisted(v: Connections) {
  const part = v.unlisted
  if (part === undefined) return true
  if (!part || !v.more || !v.seconds || !count(part.peers) || part.peers > v.more) return false
  if (!part.peers) return part.bytes === undefined && part.packets === undefined
  return (part.bytes === undefined || numbers(part.bytes)) &&
    (part.packets === undefined || numbers(part.packets))
}

// Accept only the recent, bounded view from an independently verified Full
// session. No display text is used as an identifier for a native command.
export function connectionView(data: Report | undefined, managed: boolean) {
  if (!managed || !data || data.network.state !== 'Running') return
  const v = data.connections
  const at = Date.parse(data.at)
  if (!v || !Number.isFinite(at) || !Array.isArray(v.rows) || v.rows.length > 128 || typeof v.measured !== 'boolean' ||
      !count(data.network.peers) || !count(data.network.active) || !count(data.network.expired) ||
      (v.more !== undefined && (!count(v.more) || v.rows.length !== 128)) ||
      (v.seconds !== undefined && (!v.measured || !Number.isFinite(v.seconds) || v.seconds < 1 || v.seconds > 75)) ||
      !validUnlisted(v) ||
      (v.measuring !== undefined && !label(v.measuring)) ||
      (v.secondMeasuring !== undefined && (!label(v.secondMeasuring) || !data.monitor?.paired ||
        v.secondMeasuring.toLowerCase() === v.measuring?.toLowerCase())) ||
      v.rows.length + (v.more ?? 0) + data.network.expired > data.network.peers ||
      !v.rows.every(row => validRow(row, v, at)) || new Set(v.rows.map(row => row.slot)).size !== v.rows.length || v.rows.filter(r => r.active).length > data.network.active) return
  return v
}

// One sampling interval, independent of the search, selected filter and
// expansion state. Do not turn a missing or unsafe count into a partial sum.
export function intervalSummary(v: Connections): Subtotal | undefined {
  if (!v.measured || !v.seconds || (v.more && !v.unlisted)) return
  const samples = v.rows.filter(row => row.delta !== undefined)
  const peers = samples.length + (v.unlisted?.peers ?? 0)
  if (!peers) return
  function sum(key: 'bytes' | 'packets') {
    const values = samples.map(row => key === 'bytes' ? row.delta : row.packets)
    if (v.unlisted?.peers) values.push(v.unlisted[key])
    const result = { sent: 0, received: 0 }
    for (const part of values) {
      if (!numbers(part)) return
      result.sent += part.sent
      result.received += part.received
    }
    return numbers(result) ? result : undefined
  }
  return { peers, bytes: sum('bytes'), packets: sum('packets') }
}

export function bytes(n?: number) {
  if (n === undefined || !Number.isFinite(n) || n < 0) return '—'
  if (n > 0 && n < 1) return '<1 B'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  const i = n < 1024 ? 0 : Math.min(units.length - 1, Math.floor(Math.log2(n) / 10))
  const v = n / 1024 ** i
  return Number(v.toFixed(i > 0 && v < 100 ? 1 : 0)) + ' ' + units[i]
}

export function rate(n?: number, seconds?: number) {
  return n !== undefined && seconds ? bytes(n / seconds) + '/s' : '—'
}

export function moving(row: Row) {
  return !!row.delta && (row.delta.sent > 0 || row.delta.received > 0 ||
    (row.packets?.sent ?? 0) > 0 || (row.packets?.received ?? 0) > 0)
}

const clock = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })
export function moment(at: string, value?: string) {
  if (!value) return '未记录'
  const when = new Date(value)
  return when.toDateString() === new Date(at).toDateString() ? clock.format(when) : when.toLocaleString('zh-CN', { hour12: false })
}

const outcomes = { received: '收到回包', timeout: '超时', unavailable: '无法核实', canceled: '已取消' } as const
export interface EchoSample {
  at: string
  outcome: keyof typeof outcomes
  rttMs?: number
}
// Only the locally validated, recent frames for this authorized focus.
// Keep the denominator explicit, never treat a skipped check as a lost packet.
export function echoView(data?: Report, second = false) {
  const m = data?.monitor
  if (second && m?.paired !== true || m?.paired && (m.paired !== true || m.canPair)) return
  const samples = second ? m?.secondSamples : m?.samples
  if (!data || data.network.state !== 'Running' || m?.registration !== 'approved' || m.action !== 'monitor-stop' ||
      !['running', 'gap', 'delayed'].includes(m.state) || m.revision !== data.controls?.revision ||
      !m.revision || !m.probing || !m.canPassive || m.canProbe || !Array.isArray(samples) ||
      samples.length < 1 || samples.length > 12) return
  const now = Date.parse(data.at)
  if (!Number.isFinite(now)) return
  // probeTrend checks ordering and the open lower bound at Go timestamp
  // precision. Rounding the first sample to milliseconds can drop the group.
  for (const s of samples) {
    if (!s || !s.at || !date(s.at, now) ||
        typeof s.outcome !== 'string' || !Object.hasOwn(outcomes, s.outcome) ||
        (s.outcome === 'received' ? typeof s.rttMs !== 'number' || !(s.rttMs > 0 && s.rttMs <= 3000) : s.rttMs !== undefined)) return
  }
  const received = samples.filter(s => s.outcome === 'received').length
  const timeouts = samples.filter(s => s.outcome === 'timeout').length
  const canceled = samples.filter(s => s.outcome === 'canceled').length
  const valid = received + timeouts
  const unavailable = samples.length - valid - canceled
  const rows = samples.map(s => ({
    id: s.at, at: moment(data.at, s.at), outcome: s.outcome, label: outcomes[s.outcome],
    value: s.rttMs !== undefined ? trendText(s.rttMs, 'latency') : outcomes[s.outcome],
  }))
  const trend = probeTrend(samples.map(s => ({ at: s.at, method: 'icmp', path: 'unknown', outcome: s.outcome, rtt_ms: s.rttMs ?? null })), data.at)
  if (!trend) return
  const stats = trend.series[0]?.stats // ICMP has one series, without path attribution.
  let trailingTimeouts = 0
  for (let i = rows.length - 1; i >= 0 && rows[i].outcome === 'timeout'; i--) trailingTimeouts++
  return { rows, trend, last: rows[rows.length - 1]!, valid, received, timeouts, unavailable, canceled, trailingTimeouts,
    jitter: trendText(stats?.jitter ?? null, 'jitter'),
    median: trendText(stats?.p50 ?? null, 'latency'),
    p95: trendText(stats?.p95 ?? null, 'latency'),
    loss: valid > 0 ? Number((timeouts * 100 / valid).toFixed(1)) + '%' : '暂无有效样本' }
}
