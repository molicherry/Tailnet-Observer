import type { Link } from './model'

export const series = [
  { key: 'direct_ipv4', label: '直连 IPv4', color: '#159668' },
  { key: 'direct_ipv6', label: '直连 IPv6', color: '#65bdac' },
  { key: 'peer_relay', label: 'Peer Relay', color: '#8466ce' },
  { key: 'derp', label: 'DERP', color: '#cf7d33' },
  { key: 'mixed', label: '混合路径', color: '#4983c4' },
  { key: 'active_unknown', label: '活跃 · 路径未知', color: '#94a5af' },
  { key: 'idle', label: '空闲', color: '#c5d2d3' },
  { key: 'unknown', label: '活动状态未知', color: '#6b7a89' },
  { key: 'gap', label: '无连续观测', color: '#edf1f3' },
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
export interface HistoryReport {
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
  return series.find(s => s.key === kind)?.label ?? '未知'
}

export function duration(ms?: number) {
  if (ms === undefined || ms < 0) return '—'
  if (ms === 0) return '0 秒'
  if (ms < 1000) return ms + ' 毫秒'
  if (ms < minute) return Math.floor(ms / 100) / 10 + ' 秒'
  const h = Math.floor(ms / hour)
  const m = Math.floor(ms / minute) % 60
  const s = Math.floor(ms / 1000) % 60
  return [h && h + ' 小时', m && m + ' 分', s && s + ' 秒'].filter(Boolean).join(' ')
}

function share(n: number, d: number) {
  if (!d) return '—'
  if (n > 0 && n * 1000 < d) return '<0.1%'
  if (n < d && (d - n) * 1000 < d) return '>99.9%'
  return +(100 * n / d).toFixed(1) + '%'
}

export function metrics(t: Durations, width = day) {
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
    derpShare: t.derp ? share(t.derp, known) : '—',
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
export function validReport(r: HistoryReport, source: string, link: Link, width = day, start?: number) {
  const hours = width / hour
  if (!Number.isInteger(hours) || hours < 1 || hours > 365 * 24 || !r) return false
  const max = r.aggregated ? 512 * hours : hours > 24 ? 24576 : 4096
  if (r.aggregated && start === undefined || start !== undefined && Date.parse(r.start) !== start) return false
  if (!r || r.source !== source || r.target !== link.target || r.observer_server !== link.observer_server ||
      Date.parse(r.end) - Date.parse(r.start) !== width || !validBucket(r.totals_ms, width) ||
      !Array.isArray(r.hours_ms) || r.hours_ms.length !== hours || !r.hours_ms.every(d => validBucket(d, hour)) ||
      !Array.isArray(r.minutes_ms) || !(r.minutes_ms.length === 60 || r.aggregated && !r.minutes_ms.length) ||
      !r.minutes_ms.every(d => validBucket(d, minute)) ||
      ![r.samples, r.clock_lead, r.excluded, r.change_count].every(n => Number.isSafeInteger(n) && n >= 0 && n <= max) ||
      typeof r.limited !== 'boolean' || !Array.isArray(r.changes) || r.changes.length !== Math.min(100, r.change_count)) return false
  if (!series.every(({ key }) => r.hours_ms.reduce((sum, b) => sum + (b[key] ?? 0), 0) === (r.totals_ms[key] ?? 0) &&
      (!r.minutes_ms.length || r.minutes_ms.reduce((sum, b) => sum + (b[key] ?? 0), 0) === (r.hours_ms[hours - 1][key] ?? 0)))) return false
  return r.changes.every(e => e && keys.has(e.from) && keys.has(e.to) && e.from !== e.to &&
    Date.parse(e.previous) >= Date.parse(r.start) && Date.parse(e.previous) <= Date.parse(e.at) &&
    Date.parse(e.at) <= Date.parse(r.end) && (e.return_after_ms === null ||
    Number.isSafeInteger(e.return_after_ms) && e.return_after_ms > 0 && e.return_after_ms <= width))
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
