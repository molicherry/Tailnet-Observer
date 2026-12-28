import { current, modeName } from './model.ts'
import type { NetworkSnapshot, Purpose, Usage } from './network'
import { confirmedQuality, type ProbeCount, type Quality } from './quality.ts'

// A group must reconcile with the exact measured links, not another writer
// on the same node. Unknown or partial directions never contribute a zero.
function intervalActivity(source: NetworkSnapshot['sources'][number], group: Usage, period: NonNullable<Quality['traffic']>) {
  if (group.purpose === 'monitoring' || !source.links.some(l => l.traffic_purpose === group.purpose && l.quality?.interval_probes)) return
  const targets = new Set<string>()
  let measured = 0, received = 0, timedOut = 0
  const fields = ['tx_bytes', 'rx_bytes', 'tx_packets', 'rx_packets'] as const
  const totals = fields.map(() => 0n)
  const mode = modeName(source)
  for (const l of source.links) {
    if (l.traffic_purpose !== group.purpose) continue
    if (!l.target || l.target === source.node_id || targets.has(l.target)) return
    targets.add(l.target)
    const q = confirmedQuality(l.quality, mode, source.sampled_at, l.observer_server)
    const t = q?.traffic
    if (!t) continue
    if (t.start !== period.start || t.end !== period.end || t.covered_ms !== period.covered_ms) return
    measured++
    for (const [i, k] of fields.entries()) totals[i] += BigInt(t[k])
    if (q.interval_probes) {
      received += q.interval_probes.received
      timedOut += q.interval_probes.timed_out
    }
  }
  if (measured !== group.measured || fields.some((k, i) => totals[i] !== BigInt(period[k])) ||
    !received && !timedOut || received + timedOut > (mode === 'Full' ? 1 : 36)) return
  return { method: mode === 'Full' ? 'icmp' : 'disco', received, timed_out: timedOut } satisfies ProbeCount
}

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
      const interval = traffic && intervalActivity(s, g, traffic)
      return [{ source: s, purpose: g.purpose, directions: g.directions, measured: traffic ? g.measured : undefined, traffic, interval }]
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
