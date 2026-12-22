import { current, paths, type PathKind } from './model.ts'
import type { Network } from './network.ts'

// Only consume the server's authorized, directed graph. A single-source
// snapshot or the drill-down selector is never an input to these totals.
export function networkOverview(graph: Network, now: number) {
  const nodes = graph.nodes
  const sources = nodes.flatMap(v => v.collectors)
  const seen = sources.some(s => s.registered && s.sampled_at)
  const covered = nodes.filter(v => v.collectors.some(s => s.registered && current(s.fresh_until, now))).length
  const presence = { online: 0, offline: 0, unknown: 0, conflict: 0, expired: 0 }
  for (const v of nodes) {
    if (v.connection !== 'conflict') presence[v.connection]++
    else presence.unknown++
    if (v.keyExpired) presence.expired++
    if (v.status === 'conflict' || v.connection === 'conflict') presence.conflict++
  }
  const business = graph.edges.filter(e => !e.from.monitor && !e.to.monitor)
  const active = business.filter(e => e.active)
  const available = graph.fresh > 0 && business.some(e =>
    e.reports.some(r => r.fresh && (r.activity === 'active' || r.activity === 'idle')))
  const groups = (Object.keys(paths) as PathKind[]).map(key => ({
    ...paths[key], key, count: active.filter(e => e.path === key).length,
  }))
  const known = active.filter(e => e.path !== 'unknown').length
  const conflicting = active.filter(e => e.different).length
  const silent = sources.filter(s => s.registered && s.reporting_until && !current(s.reporting_until, now)).length
  return { presence, covered, sources, seen, business, active, available, known, conflicting, groups, silent }
}
