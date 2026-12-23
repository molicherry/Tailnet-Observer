import { current, modeName } from './model.ts'
import type { NetworkSnapshot, Purpose } from './network'
import { confirmedQuality } from './quality.ts'

// Server totals cover just one source and one pair of contiguous frames.
// Never retain a measured zero after expiry or combine opposite directions.
export function usageRows(snapshot: NetworkSnapshot, now: number) {
  return snapshot.sources.flatMap(s => {
    if (!s.registered) return []
    const host = snapshot.receiver_mode === 'host'
    const counts = { business: 0, monitoring: 0, mixed: 0 }
    for (const l of s.links) {
      const purpose: Purpose = host && (s.local || l.observer_server) ? 'mixed' : l.observer_server ? 'monitoring' : 'business'
      if (purpose !== l.traffic_purpose) return []
      counts[purpose]++
    }
    return (s.usage ?? []).flatMap(g => {
      if (g.directions !== counts[g.purpose] || !g.directions || !Number.isInteger(g.measured) ||
        g.measured < 0 || g.measured > g.directions || s.usage?.filter(other => other.purpose === g.purpose).length !== 1) return []
      const fresh = current(s.fresh_until, now)
      const traffic = fresh && g.measured ? confirmedQuality({ traffic: g.traffic }, modeName(s), s.sampled_at)?.traffic : undefined
      return [{ source: s, purpose: g.purpose, directions: g.directions, measured: traffic ? g.measured : undefined, traffic }]
    })
  })
}

export function uploadRows(snapshot: NetworkSnapshot, now: number) {
  return snapshot.sources.flatMap(s => {
    const v = s.reports
    if (!s.registered || s.local || !v || !Number.isSafeInteger(v.requests) || v.requests < 1 ||
      typeof v.bytes !== 'string' || !/^[1-9][0-9]{0,19}$/.test(v.bytes) || BigInt(v.bytes) >= 1n << 64n) return []
    const start = Date.parse(v.start), end = Date.parse(v.end), last = Date.parse(v.last)
    if (v.end !== snapshot.server_time || !(start <= last && last <= end && end - start <= 300000 && now - last < 300000)) return []
    return [{ source: s, ...v }]
  })
}
