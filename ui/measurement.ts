export const nanosPerMs = 1_000_000n

// Parse whole UTC seconds with Date and keep Go's fractional seconds intact.
// Date.parse alone collapses distinct instants near the ends of a window.
export function utcNanos(value: string): bigint | undefined {
  if (typeof value !== 'string') return
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?(?:Z|[+-]00:00)$/.exec(value)
  if (!parts) return
  const ms = Date.parse(parts[1] + 'Z')
  if (!Number.isFinite(ms) || new Date(ms).toISOString().slice(0, 19) !== parts[1]) return
  return BigInt(ms) * nanosPerMs + BigInt((parts[2] ?? '').padEnd(9, '0'))
}

// Only one confirmed direction and method per call. Keep the original time
// axis even for sparse and truncated reports. No interpolation between bins.
const paths = ['unknown', 'direct_ipv4', 'direct_ipv6', 'derp', 'peer_relay'] as const
export type ProbePath = typeof paths[number]
export interface Measurement {
  at: string
  method: 'disco' | 'icmp'
  path: ProbePath
  outcome: 'received' | 'timeout' | 'unavailable' | 'canceled'
  rtt_ms: number | null
}

export function latencyStats(values: readonly number[]) {
  if (!values.length) return
  const sorted = [...values].sort((a, b) => a - b)
  const rank = (q: number) => sorted[Math.ceil(q * values.length / 100) - 1]!
  let distance = 0
  for (let i = 1; i < values.length; i++) distance += Math.abs(values[i]! - values[i - 1]!)
  return { count: values.length, p50: rank(50), p95: rank(95), p99: rank(99),
    jitter: values.length > 1 ? distance / (values.length - 1) : null }
}

interface PathSlot { samples: number[]; changes: number[] }
type Slot = {
  start: number; end: number; received: number; timeouts: number; excluded: number
  byPath: Partial<Record<ProbePath, PathSlot>>
}
const hour = 3600000n * nanosPerMs

// An explicit server range is half-open. Locally, the last sample can have
// the same timestamp as the snapshot and entries exactly one hour old expire.
export function probeTrend(samples: readonly Measurement[], end: string, start?: string) {
  const upper = utcNanos(end)
  if (upper === undefined || !samples.length || samples.length > (start ? 256 : 12)) return
  const lower = start === undefined ? upper - hour : utcNanos(start)
  if (lower === undefined || lower >= upper) return
  const span = upper - lower
  const count = span <= hour ? 12 : 24
  const edge = (i: number) => Number((lower + span * BigInt(i) / BigInt(count)) / nanosPerMs)
  const slots: Slot[] = Array.from({ length: count }, (_, i) => ({
    start: edge(i), end: edge(i + 1), received: 0, timeouts: 0, excluded: 0, byPath: {},
  }))
  const method = samples[0]?.method
  if (method !== 'icmp' && method !== 'disco') return
  let previous = lower
  const byPath = new Map<ProbePath, number[]>()
  for (const s of samples) {
    if (!s || s.method !== method || !paths.includes(s.path) ||
      (method === 'icmp' && s.path !== 'unknown')) return
    const time = utcNanos(s.at)
    if (time === undefined || time < previous || time > upper ||
      (start === undefined ? time === previous : time === upper)) return
    previous = time
    const slot = slots[Math.min(count - 1, Number((time - lower) * BigInt(count) / span))]!
    const value = s.rtt_ms
    if (s.outcome === 'received') {
      if (typeof value !== 'number' || !(value > 0 && value <= 3000)) return
      const all = byPath.get(s.path) ?? []
      const bucket: PathSlot = slot.byPath[s.path] ??= { samples: [], changes: [] }
      // A pair belongs to the bucket of its later observation. Never
      // compare two different paths, or convert timeouts into latencies.
      if (all.length) bucket.changes.push(Math.abs(value - all[all.length - 1]!))
      bucket.samples.push(value)
      all.push(value)
      byPath.set(s.path, all)
      slot.received++
    } else {
      if (value !== null || s.path !== 'unknown') return
      if (s.outcome === 'timeout') slot.timeouts++
      else if (s.outcome === 'unavailable' || s.outcome === 'canceled') slot.excluded++
      else return
    }
  }
  const series = [...byPath].map(([path, values]) => ({ path, stats: latencyStats(values)! }))
  return { method, slots, series }
}

export type ProbeTrendData = NonNullable<ReturnType<typeof probeTrend>>
export type Metric = 'latency' | 'jitter' | 'loss'
export function trendValue(slot: Slot, metric: Metric, path?: ProbePath): number | null {
  if (metric === 'loss') {
    const valid = slot.received + slot.timeouts
    return valid ? slot.timeouts * 100 / valid : null
  }
  const data = path && slot.byPath[path]
  if (!data) return null
  if (metric === 'latency') return latencyStats(data.samples)?.p50 ?? null
  return data.changes.length ? data.changes.reduce((sum, n) => sum + n, 0) / data.changes.length : null
}

export function trendText(v: number | null, metric: Metric): string {
  if (v === null) return '—'
  const value = v > 0 && v < .1 ? '<0.1' : Number(v.toFixed(1)).toString()
  return value + (metric === 'loss' ? '%' : ' ms')
}
