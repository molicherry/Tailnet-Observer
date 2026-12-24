import type { PathKind } from './model'
import type { Probe } from './history'
import { latencyStats } from '../../ui/measurement.ts'
import { validPassive, type PassiveQuality } from '../../ui/passive.ts'

export interface ProbeStats {
  method: 'icmp' | 'disco'
  first: string
  last: string
  sent: number
  received: number
  timed_out: number
  excluded: number
  loss_percent: number | null
  paths: { path: PathKind; count: number; p50_ms: number; p95_ms: number; p99_ms: number; jitter_ms?: number | null }[]
  limited: boolean
}
export interface Quality {
  passive?: PassiveQuality
  traffic?: {
    start: string; end: string; covered_ms: number
    tx_bytes: string; rx_bytes: string; tx_packets: string; rx_packets: string
  }
  probes?: ProbeStats
}

export function validStats(s: ProbeStats, method: Probe['method'], samples?: Probe[]) {
  if (!s || s.method !== method || !Number.isFinite(Date.parse(s.first)) || !(Date.parse(s.first) <= Date.parse(s.last)) ||
    ![s.received, s.timed_out, s.excluded, s.sent].every(n => Number.isInteger(n) && n >= 0) ||
    s.sent !== s.timed_out + s.received || s.sent + s.excluded < 1 || s.sent + s.excluded > 256 ||
    typeof s.limited !== 'boolean' || !Array.isArray(s.paths) || s.paths.length > 5 ||
    new Set(s.paths.map(p => p?.path)).size !== s.paths.length) return false
  if (s.sent === 0 ? s.loss_percent !== null : typeof s.loss_percent !== 'number' ||
    !Number.isFinite(s.loss_percent) || Math.abs(s.loss_percent - 100 * s.timed_out / s.sent) > 1e-7) return false
  if (samples && (s.first !== samples[0]?.at || s.last !== samples.at(-1)?.at ||
    s.sent + s.excluded !== samples.length || s.timed_out !== samples.filter(p => p.outcome === 'timeout').length ||
    s.received !== samples.filter(p => p.outcome === 'received').length)) return false
  let count = 0
  for (const p of s.paths) {
    if (!p || !Number.isInteger(p.count) || p.count <= 0 || (method === 'icmp' && p.path !== 'unknown') ||
      !['direct_ipv4', 'direct_ipv6', 'derp', 'peer_relay', 'unknown'].includes(p.path) ||
      ![p.p50_ms, p.p95_ms, p.p99_ms].every(Number.isFinite) ||
      !(0 < p.p50_ms && p.p50_ms <= p.p95_ms && p.p95_ms <= p.p99_ms && p.p99_ms <= 3000)) return false
    if (p.jitter_ms !== undefined && (p.count < 2 ? p.jitter_ms !== null :
      typeof p.jitter_ms !== 'number' || !Number.isFinite(p.jitter_ms) || p.jitter_ms < 0 || p.jitter_ms >= 3000)) return false
    if (samples) {
      const values = samples.filter(r => r.path === p.path && r.outcome === 'received').map(r => r.rtt_ms!)
      const stats = latencyStats(values)
      if (!stats || stats.count !== p.count || p.p50_ms !== stats.p50 || p.p95_ms !== stats.p95 || p.p99_ms !== stats.p99) return false
      if (p.jitter_ms != null && (stats.jitter === null || Math.abs(p.jitter_ms - stats.jitter) > 1e-7)) return false
    }
    count += p.count
  }
  return count === s.received
}

export function confirmedQuality(q: Quality | undefined, mode: string, at?: string | null, monitor?: boolean): Quality | undefined {
  if (!q || !at || (mode !== 'Full' && mode !== 'Embedded')) return
  const t = q.traffic
  const p = q.probes
  const integer = (x: string) => typeof x === 'string' && /^(0|[1-9]\d{0,19})$/.test(x) && BigInt(x) < 1n << 64n
  const traffic = t && t.end === at && [t.tx_bytes, t.rx_bytes, t.tx_packets, t.rx_packets].every(integer) &&
    Number.isInteger(t.covered_ms) && t.covered_ms > 0 && t.covered_ms < 60000 &&
    Math.abs(Date.parse(t.end) - Date.parse(t.start) - t.covered_ms) <= 1001 ? t : undefined
  const probes = p && !monitor && validStats(p, mode === 'Full' ? 'icmp' : 'disco') &&
    Date.parse(p.first) >= Date.parse(at) - 3600_000 && Date.parse(p.last) <= Date.parse(at) ? p : undefined
  const passive = mode === 'Full' && traffic && q.passive && validPassive(q.passive) ? q.passive : undefined
  return traffic || probes ? { traffic, probes, ...(passive ? { passive } : {}) } : undefined
}

export function lossText(s?: ProbeStats) {
  return s?.loss_percent == null ? '—' : Number(s.loss_percent.toFixed(1)) + '%'
}

export function byteText(raw: string) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
  let index = 0, n = Number(raw)
  while (n >= 1024 && index < units.length - 1) { n /= 1024; index++ }
  return Number(n.toFixed(index ? 1 : 0)) + ' ' + units[index]
}
