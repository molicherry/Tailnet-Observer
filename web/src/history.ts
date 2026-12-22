import { ui } from './locale.ts'
import { display } from './preferences.ts'
import type { Link, PathKind } from './model'
import { validStats, type ProbeStats } from './quality.ts'

export const series = [
  { key: 'direct_ipv4', get label() { return ui('直连 IPv4') }, color: '#159668' },
  { key: 'direct_ipv6', get label() { return ui('直连 IPv6') }, color: '#65bdac' },
  { key: 'peer_relay', label: 'Peer Relay', color: '#8466ce' },
  { key: 'derp', label: 'DERP', color: '#cf7d33' },
  { key: 'mixed', get label() { return ui('混合路径') }, color: '#4983c4' },
  { key: 'active_unknown', get label() { return ui('活跃 · 路径未知') }, color: '#94a5af' },
  { key: 'idle', get label() { return ui('空闲') }, color: '#c5d2d3' },
  { key: 'unknown', get label() { return ui('活动状态未知') }, color: '#6b7a89' },
  { key: 'gap', get label() { return ui('无连续观测') }, color: '#edf1f3' },
] as const

export type Kind = typeof series[number]['key']
export type Durations = Partial<Record<Kind, number>>
export interface Change {
  from: Kind
  to: Kind
  previous: string
  at: string
  return_after_ms: number | null
}
type Transport = Exclude<PathKind, 'unknown'>
const transports: Transport[] = ['direct_ipv4', 'direct_ipv6', 'peer_relay', 'derp']
export const changes = {
  get 'path.selected'() { return ui('首次选定') },
  get 'path.changed'() { return ui('选路变化') },
  get 'path.degraded'() { return ui('转为中继') },
  get 'path.recovered'() { return ui('恢复直连') },
} as const

export interface Traffic {
  paths: { path: Transport; tx_bytes: string; rx_bytes: string; tx_packets: string; rx_packets: string }[]
  intervals: number
  covered_ms: number
  breaks: number
  resets: number
  events: { at: string; previous: PathKind; current: PathKind; event: keyof typeof changes }[]
  events_limited: boolean
  event_gaps: number
}

export const triggers = { get direct_to_derp() { return ui('直连转为持续 DERP') }, get high_rtt() { return ui('连续延迟升高') }, get focus() { return ui('重点链路采样') } } as const
export const outcomes = { get received() { return ui('收到回应') }, get timeout() { return ui('超时') }, get unavailable() { return ui('无法测量') }, get canceled() { return ui('已取消') } } as const
export interface Probe {
  at: string
  method: 'disco' | 'icmp'
  trigger: keyof typeof triggers
  outcome: keyof typeof outcomes
  path: PathKind
  attempt: number
  hourly_session: number
  rtt_ms: number | null
}

export function jitterText(ms?: number | null) {
  return ms === 0 ? '0 ms' : rttText(ms ?? null)
}

export function rttText(ms: number | null) {
  if (ms === null || !Number.isFinite(ms) || ms <= 0 || ms > 3000) return '—'
  return ms < 0.1 ? '<0.1 ms' : +(ms.toFixed(1)) + ' ms'
}

const nanosPerMs = 1_000_000n

// Parse whole UTC seconds with Date and keep Go's fractional seconds intact.
// Date.parse alone collapses distinct instants near the ends of a window.
function utcNanos(value: string): bigint | undefined {
  if (typeof value !== 'string') return
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(?:Z|[+-]00:00)$/.exec(value)
  if (!parts) return
  const ms = Date.parse(parts[1] + 'Z')
  if (!Number.isFinite(ms) || new Date(ms).toISOString().slice(0, 19) !== parts[1]) return
  return BigInt(ms) * nanosPerMs + BigInt((parts[2] ?? '').padEnd(9, '0'))
}

function validProbes(r: HistoryReport, embedded: boolean, start: bigint, end: bigint) {
  if (r.probes === undefined) return r.probes_limited === undefined && r.probe_stats === undefined
  if (r.observer_server || r.aggregated || !r.traffic ||
      !Array.isArray(r.probes) || !r.probes.length || r.probes.length > 256 ||
      (r.probes_limited !== undefined && (typeof r.probes_limited !== 'boolean' || r.probes_limited && r.probes.length !== 256))) return false
  let last = start
  return r.probes.every(p => {
    if (!p || Object.keys(p).length !== 8 || typeof p.at !== 'string' ||
        (embedded ? p.method !== 'disco' : p.method !== 'icmp' || p.trigger !== 'focus' || p.path !== 'unknown') ||
        typeof p.trigger !== 'string' || !Object.hasOwn(triggers, p.trigger) ||
        typeof p.outcome !== 'string' || !Object.hasOwn(outcomes, p.outcome) ||
        !Number.isInteger(p.attempt) || p.attempt < 1 || p.attempt > (p.trigger === 'focus' ? 1 : 3) ||
        !Number.isInteger(p.hourly_session) || p.hourly_session < 1 || p.hourly_session > 12) return false
    const at = utcNanos(p.at)
    if (at === undefined || at < last || at >= end) return false
    last = at
    if (p.outcome !== 'received') return p.path === 'unknown' && p.rtt_ms === null
    return (p.path === 'unknown' || transports.includes(p.path)) &&
      typeof p.rtt_ms === 'number' && Number.isFinite(p.rtt_ms) && p.rtt_ms > 0 && p.rtt_ms <= 3000
  }) && (r.probe_stats === undefined || (validStats(r.probe_stats, embedded ? 'disco' : 'icmp', r.probes) &&
    r.probe_stats.limited === !!r.probes_limited))
}

function validCount(value: string) {
  return typeof value === 'string' && /^(0|[1-9][0-9]{0,19})$/.test(value) && BigInt(value) <= 18446744073709551615n
}
export function countText(value: string) {
  return validCount(value) ? BigInt(value).toLocaleString(display.locale) : '—'
}

function validTraffic(t: Traffic, start: bigint, end: bigint, limit: number) {
  if (!t || ![t.intervals, t.event_gaps, t.breaks, t.resets].every(n => Number.isSafeInteger(n) && n >= 0 && n <= limit) ||
    t.resets > t.breaks || t.intervals + t.breaks > limit || typeof t.events_limited !== 'boolean' ||
    !Number.isSafeInteger(t.covered_ms) || t.covered_ms < 0 || t.covered_ms > Number((end - start) / nanosPerMs) || (!t.intervals && t.covered_ms) ||
    !Array.isArray(t.paths) || t.paths.length !== (t.intervals ? transports.length : 0) ||
    !Array.isArray(t.events) || t.events.length > 100) return false
  if (!t.paths.every((p, i) => p && p.path === transports[i] &&
    [p.tx_bytes, p.rx_bytes, p.tx_packets, p.rx_packets].every(validCount))) return false
  const path = (p: PathKind) => p === 'unknown' || transports.includes(p)
  const direct = (p: PathKind) => p === 'direct_ipv4' || p === 'direct_ipv6'
  const relay = (p: PathKind) => p === 'peer_relay' || p === 'derp'
  let last = start
  return t.events.every(e => {
    if (!e || !path(e.previous) || !path(e.current) || e.previous === e.current || typeof e.at !== 'string') return false
    const at = utcNanos(e.at)
    if (at === undefined || at < last || at > end) return false
    last = at
    if (e.event === 'path.selected') return e.previous === 'unknown'
    if (direct(e.previous) && relay(e.current)) return e.event === 'path.degraded'
    if (relay(e.previous) && direct(e.current)) return e.event === 'path.recovered'
    return e.event === 'path.changed'
  })
}

export interface HistoryReport {
  probe_stats?: ProbeStats
  traffic?: Traffic
  probes?: Probe[]
  probes_limited?: boolean
  aggregated?: boolean
  finding?: import('./model').Finding
  source: string
  target: string
  observer_server: boolean
  start: string
  end: string
  samples: number
  clock_lead: number
  excluded: number
  limited: boolean
  totals_ms: Durations
  hours_ms: Durations[]
  minutes_ms: Durations[]
  change_count: number
  changes: Change[]
}

export const minute = 60000
export const hour = 60 * minute
export const day = 24 * hour

export function label(kind: Kind) {
  return series.find(s => s.key === kind)?.label ?? ui('未知')
}

export function duration(ms?: number) {
  if (ms === undefined || ms < 0) return '—'
  if (ms === 0) return ui('0 秒')
  if (ms < 1000) return ms + ui(' 毫秒')
  if (ms < minute) return Math.floor(ms / 100) / 10 + ui(' 秒')
  const h = Math.floor(ms / hour)
  const m = Math.floor(ms / minute) % 60
  const s = Math.floor(ms / 1000) % 60
  return [h && h + ui(' 小时'), m && m + ui(' 分'), s && s + ui(' 秒')].filter(Boolean).join(' ')
}

function share(n: number, d: number) {
  if (!d) return '—'
  if (n > 0 && n * 1000 < d) return '<0.1%'
  if (n < d && (d - n) * 1000 < d) return '>99.9%'
  return +(100 * n / d).toFixed(1) + '%'
}

export function metrics(t: Durations, width = day, core = false) {
  const direct = (t.direct_ipv4 ?? 0) + (t.direct_ipv6 ?? 0)
  const known = direct + (t.peer_relay ?? 0) + (t.derp ?? 0) + (t.mixed ?? 0)
  const active = known + (t.active_unknown ?? 0)
  const covered = active + (t.idle ?? 0) + (t.unknown ?? 0)
  return {
    direct, known, active, covered,
    coverage: covered ? share(covered, width) : '—',
    knownShare: share(known, active),
    directShare: share(direct, known),
    // The current Lite collector cannot confirm an exclusive DERP path.
    derpShare: core || t.derp ? share(t.derp ?? 0, known) : '—',
  }
}

const keys = new Set<string>(series.map(s => s.key))
function validBucket(d: Durations, width: number) {
  if (!d || typeof d !== 'object' || Array.isArray(d)) return false
  let sum = 0
  for (const [key, value] of Object.entries(d)) {
    if (!keys.has(key) || !Number.isSafeInteger(value) || value < 0 || value > width) return false
    sum += value
  }
  return sum === width
}

// Late responses or a partial response must never populate a different direction.
export function validReport(r: HistoryReport, source: string, link: Link, width = day, start?: number, embedded = false) {
  const hours = width / hour
  if (!Number.isInteger(hours) || hours < 1 || hours > 365 * 24 || !r) return false
  const lower = utcNanos(r.start)
  const upper = utcNanos(r.end)
  if (lower === undefined || upper === undefined || upper - lower !== BigInt(width) * nanosPerMs ||
      !validProbes(r, embedded, lower, upper)) return false
  const max = r.aggregated ? 512 * hours : hours > 24 ? 64512 : 9216
  if (link.core && !r.aggregated) {
    if (!r.traffic || !validTraffic(r.traffic, lower, upper, max)) return false
  } else if (r.traffic !== undefined) return false
  if (r.aggregated && start === undefined || start !== undefined && (!Number.isSafeInteger(start) || lower !== BigInt(start) * nanosPerMs)) return false
  if (r.source !== source || r.target !== link.target || r.observer_server !== link.observer_server ||
      !validBucket(r.totals_ms, width) ||
      !Array.isArray(r.hours_ms) || r.hours_ms.length !== hours || !r.hours_ms.every(d => validBucket(d, hour)) ||
      !Array.isArray(r.minutes_ms) || !(r.minutes_ms.length === 60 || r.aggregated && !r.minutes_ms.length) ||
      !r.minutes_ms.every(d => validBucket(d, minute)) ||
      ![r.samples, r.clock_lead, r.excluded, r.change_count].every(n => Number.isSafeInteger(n) && n >= 0 && n <= max) ||
      typeof r.limited !== 'boolean' || !Array.isArray(r.changes) || r.changes.length !== Math.min(100, r.change_count)) return false
  if (!series.every(({ key }) => r.hours_ms.reduce((sum, b) => sum + (b[key] ?? 0), 0) === (r.totals_ms[key] ?? 0) &&
      (!r.minutes_ms.length || r.minutes_ms.reduce((sum, b) => sum + (b[key] ?? 0), 0) === (r.hours_ms[hours - 1][key] ?? 0)))) return false
  return r.changes.every(e => {
    if (!e || !keys.has(e.from) || !keys.has(e.to) || e.from === e.to) return false
    const previous = utcNanos(e.previous)
    const at = utcNanos(e.at)
    return previous !== undefined && at !== undefined && lower <= previous && previous <= at && at <= upper &&
      (e.return_after_ms === null || Number.isSafeInteger(e.return_after_ms) && e.return_after_ms > 0 && e.return_after_ms <= width)
  })
}

export function columns(data: Durations[], end: number, step: number) {
  const start = end - data.length * step
  return data.map((bucket, i) => {
    let used = 0
    const segments = series.flatMap(s => {
      const value = bucket[s.key] ?? 0
      if (!value) return []
      const height = value * 100 / step
      used += height
      return [{ ...s, height, y: 100 - used, value }]
    })
    return { start: start + i * step, end: start + (i + 1) * step, segments }
  })
}
