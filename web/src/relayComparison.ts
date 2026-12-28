// One core writer and peer in both periods. Counters never pass through a
// JS number. Names in selection events cannot identify a byte's relay.
export interface RelayVolume { tx: string; rx: string; derp_tx: string; derp_rx: string }
interface Timing { samples: number; p50_ms: number; p95_ms: number }
export type Method = 'icmp' | 'disco'
interface Attempts {
  method: Method
  sent: number
  received: number
  excluded: number
  all?: Timing
  derp?: Timing
}
export interface Period {
  covered_ms: number
  known_ms: number
  unknown_ms: number
  idle_ms: number
  derp_ms: number
  breaks: number
  event_gaps: number
  limited: boolean
  volume?: RelayVolume
  probes: Attempts[]
  probes_limited: boolean
}
export interface Comparison { source: string; target: string; cut: number; hours: number; before: Period; after: Period }

const whole = (n: number) => Number.isSafeInteger(n) && n >= 0
function decimal(n: string, max: bigint) {
  return typeof n === 'string' && /^(0|[1-9][0-9]{0,19})$/.test(n) && BigInt(n) <= max
}
function validVolume(v: RelayVolume) {
  const max = (1n << 64n) - 1n
  return v && decimal(v.tx, 4n * max) && decimal(v.rx, 4n * max) &&
    decimal(v.derp_tx, max) && decimal(v.derp_rx, max) &&
    BigInt(v.derp_tx) <= BigInt(v.tx) && BigInt(v.derp_rx) <= BigInt(v.rx)
}
function validTiming(t: Timing, count: number) {
  return t && whole(t.samples) && t.samples > 0 && t.samples <= count && Number.isFinite(t.p50_ms) &&
    Number.isFinite(t.p95_ms) && t.p50_ms > 0 && t.p95_ms >= t.p50_ms && t.p95_ms <= 3000
}
function validAttempts(p: Attempts) {
  return !!p && (p.method === 'disco' || p.method === 'icmp') && whole(p.sent) && whole(p.received) &&
    whole(p.excluded) && p.received <= p.sent && p.sent + p.excluded > 0 && p.sent + p.excluded <= 256 &&
    (p.received === 0 ? p.all === undefined : !!p.all && validTiming(p.all, p.received) && p.all.samples === p.received) &&
    (p.derp === undefined || p.method === 'disco' && validTiming(p.derp, p.received))
}
function validPeriod(p: Period, span: number) {
  return !!p && [p.covered_ms, p.known_ms, p.unknown_ms, p.derp_ms, p.idle_ms, p.breaks, p.event_gaps].every(whole) &&
    p.covered_ms <= span && p.known_ms + p.unknown_ms + p.idle_ms === span && p.derp_ms <= p.known_ms &&
    typeof p.limited === 'boolean' && typeof p.probes_limited === 'boolean' &&
    (p.volume === undefined ? p.covered_ms === 0 : validVolume(p.volume)) &&
    Array.isArray(p.probes) && p.probes.length <= 2 && p.probes.every(validAttempts) &&
    new Set(p.probes.map(v => v.method)).size === p.probes.length &&
    p.probes.reduce((n, s) => n + s.sent + s.excluded, 0) <= 256
}
export function validComparison(v: Comparison, source: string, target: string, cut: number, hours: number) {
  return !!v && source !== target && v.source === source && v.target === target && v.cut === cut && v.hours === hours &&
    Number.isSafeInteger(cut) && cut > 0 && cut % 60 === 0 && Number.isInteger(hours) && hours >= 1 && hours <= 84 &&
    validPeriod(v.before, hours * 3600000) && validPeriod(v.after, hours * 3600000)
}

// Rounding must not turn a non-zero amount into zero or partial into full.
export function portion(n: bigint | number, total: bigint | number) {
  const a = BigInt(n), b = BigInt(total)
  if (b <= 0n || a < 0n || a > b) return '—'
  if (a > 0n && a * 1000n < b) return '<0.1%'
  if (a < b && (b - a) * 1000n < b) return '>99.9%'
  return Number((a * 1000n + b / 2n) / b) / 10 + '%'
}

export function usage(v?: RelayVolume) {
  if (!v) return { label: '—', observed: false }
  const via = BigInt(v.derp_tx) + BigInt(v.derp_rx)
  return { label: portion(via, BigInt(v.tx) + BigInt(v.rx)), observed: via > 0n }
}
export function shareChange(a: Period, b: Period) {
  if (!a.volume || !b.volume || a.limited || b.limited) return '—'
  const d = (v: RelayVolume) => BigInt(v.tx) + BigInt(v.rx)
  const n = (v: RelayVolume) => BigInt(v.derp_tx) + BigInt(v.derp_rx)
  const x = a.volume, y = b.volume
  const total = d(x) * d(y)
  if (!total) return '—'
  const delta = n(y) * d(x) - n(x) * d(y)
  if (!delta) return '0'
  const raw = (delta > 0n ? delta : -delta) * 1000n
  if (raw < total) return delta < 0n ? '−<0.1' : '+<0.1'
  return (delta < 0n ? '−' : '+') + Number((raw + total / 2n) / total) / 10
}

export function reachability(p: Period, method: Method) {
  const a = p.probes.find(v => v.method === method)
  if (!a || !a.sent) return '—'
  return portion(a.received, a.sent) + ' · ' + a.received + '/' + a.sent
}
export function latency(p: Period, method: Method, via = false) {
  const a = p.probes.find(v => v.method === method)
  const t = via ? a?.derp : a?.all
  if (!t) return '—'
  const ms = (v: number) => v < 0.01 ? '<0.01' : String(+v.toFixed(2))
  return ms(t.p50_ms) + ' / ' + ms(t.p95_ms) + ' ms · n=' + t.samples
}

export function excluded(p: Period) {
  return p.probes.reduce((n, v) => n + v.excluded, 0)
}

interface Signal {
  method: Method
  metric: 'reachability' | 'derp_p95'
  before: string
  after: string
}

// A manual cut is context, not proof of a deployment. Require both
// windows to meet the same denominator and suppress truncated periods.
// A reply deficit is end-to-end: no path can be assigned to a timeout.
export function changesToReview(v: Comparison): Signal[] {
  if (!v || !validComparison(v, v.source, v.target, v.cut, v.hours) ||
    [v.before, v.after].some(p => p.limited || p.probes_limited || p.breaks || p.event_gaps || !p.covered_ms) ||
    !usage(v.after.volume).observed) return []
  const signals: Signal[] = []
  for (const a of v.before.probes) {
    const b = v.after.probes.find(p => p.method === a.method)
    if (!b || a.sent < 5 || b.sent < 5) continue
    if (a.received * b.sent > b.received * a.sent) {
      signals.push({ method: a.method, metric: 'reachability',
        before: reachability(v.before, a.method), after: reachability(v.after, a.method) })
    }
    if (a.method === 'disco' && a.derp && b.derp && a.derp.samples >= 5 && b.derp.samples >= 5 &&
      a.derp.p95_ms < b.derp.p95_ms) {
      const value = (t: Timing) => String(t.p95_ms) + ' ms · n=' + t.samples
      signals.push({ method: a.method, metric: 'derp_p95', before: value(a.derp), after: value(b.derp) })
    }
  }
  return signals
}
