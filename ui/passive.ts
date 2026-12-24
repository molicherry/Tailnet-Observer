// Shared by the installed desktop and private dashboard. Percentiles come
// from authenticated, same-direction samples. Never derive missing evidence
// from throughput, a selected route or an ICMP result.
export type HeartbeatPath = 'direct_ipv4' | 'direct_ipv6' | 'peer_relay'
export interface PassiveQuality {
  intervals: number
  positions: number
  missing: number
  loss_percent: number | null
  limited: boolean
  paths: {
    path: HeartbeatPath
    count: number
    p50_ms: number
    p95_ms: number
    p99_ms: number
    jitter_ms: number | null
  }[]
}

export function validPassive(v: PassiveQuality, intervals = 1) {
  if (!v || !Number.isSafeInteger(intervals) || intervals < 1 || intervals > 64512 ||
      !Number.isSafeInteger(v.intervals) || v.intervals < 1 || v.intervals > intervals ||
      !Number.isSafeInteger(v.positions) || v.positions < 0 || v.positions > v.intervals * 0xffffffff ||
      !Number.isSafeInteger(v.missing) || v.missing < 0 || v.missing > v.positions ||
      typeof v.limited !== 'boolean' || !Array.isArray(v.paths) || v.paths.length > Math.min(3, v.intervals) ||
      (!v.positions && !v.paths.length) || (v.limited && !v.paths.length)) return false
  if (v.positions === 0 ? v.loss_percent !== null :
      !Number.isFinite(v.loss_percent) || v.loss_percent === null ||
      Math.abs(v.loss_percent - 100 * v.missing / v.positions) > 1e-10) return false
  const names = new Set<string>()
  let n = 0
  for (const p of v.paths) {
    if (!p || !['direct_ipv4', 'direct_ipv6', 'peer_relay'].includes(p.path) || names.has(p.path) ||
        !Number.isSafeInteger(p.count) || p.count <= 0 ||
        ![p.p50_ms, p.p95_ms, p.p99_ms].every(x => Number.isFinite(x) && x >= 0.001 && x <= 10000) ||
        p.p50_ms > p.p95_ms || p.p95_ms > p.p99_ms ||
        (p.count === 1 && p.p50_ms !== p.p99_ms) ||
        (p.jitter_ms !== null && (p.count < 2 || !Number.isFinite(p.jitter_ms) || p.jitter_ms < 0 || p.jitter_ms > 10000)) ||
        (p.count > v.intervals && p.jitter_ms === null)) return false
    names.add(p.path)
    n += p.count
  }
  return n <= v.intervals * 24
}

export function passiveLoss(n: number | null) {
  if (n === null) return '—'
  if (n > 0 && n < 0.01) return '<0.01%'
  if (n < 100 && n > 99.99) return '>99.99%'
  return Math.round(n * 100) / 100 + '%'
}

export function passiveTime(n: number | null | undefined) {
  if (n == null) return '—'
  if (n > 0 && n < 0.01) return '<0.01 ms'
  return Number(n.toFixed(n < 10 ? 2 : 1)) + ' ms'
}
