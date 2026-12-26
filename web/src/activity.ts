import { nanosPerMs, utcNanos } from '../../ui/measurement.ts'
import { transition, type Change } from '../../ui/transition.ts'
import { validRelay } from '../../ui/observer.ts'
import { modeName, type PathKind, type Source } from './model.ts'
import { networkURL, projectNetwork, type NetworkSnapshot } from './network.ts'

export interface Evidence {
  at: string
  event: Change | 'probe.completed'
  target: string
  severity: 'info' | 'warn'
  previous?: PathKind
  current?: PathKind
  previous_relay?: string
  current_relay?: string
  method?: 'icmp' | 'disco'
  outcome?: 'timeout'
}

interface TimelineEntry {
  key: string; stamp: bigint; direction: string; from: string; to: string
  writer: Source; evidence: Evidence; url: string; occurrences: number
}
function verified(event: Evidence, s: Source) {
  if (!validRelay(event.previous ?? 'unknown', event.previous_relay) ||
    !validRelay(event.current ?? 'unknown', event.current_relay) ||
    (modeName(s) !== 'Full' && (event.previous_relay || event.current_relay))) return false
  if (event.event === 'probe.completed') {
    return event.method === (modeName(s) === 'Full' ? 'icmp' : 'disco') && event.outcome === 'timeout'
      && event.previous === undefined && event.current === undefined && event.severity === 'info'
  }
  if (!event.previous || !event.current || event.outcome !== undefined || event.method !== undefined) return false
  const kind = transition(event.previous, event.current, event.event === 'path.selected')
  return kind !== undefined && kind === event.event && event.severity === (kind === 'path.degraded' ? 'warn' : 'info')
}

// Use only each writer's own authorized links. Different writers can have
// legitimately different observations at the very same instant.
export function activity(snapshot: NetworkSnapshot, now: number) {
  const graph = projectNetwork(snapshot, now)
  const names = new Map(graph.nodes.map(v => [v.id, v.duplicate ? v.name + ' · ' + v.id : v.name]))
  const rows = new Map<string, TimelineEntry>()
  const limited: string[] = []
  const expired = graph.nodes.filter(v => !v.monitor && v.keyExpired)
  const silent = snapshot.sources.filter(s => s.registered && s.reporting_until && Date.parse(s.reporting_until) <= now)
  const end = utcNanos(snapshot.server_time)
  const since = end === undefined ? undefined : end - 3600000n * nanosPerMs
  let coverage = 0
  let incomplete = false
  for (const s of snapshot.sources) {
    if (!s.registered || !s.sampled_at || !['Full','Embedded'].includes(modeName(s))) continue
    const group = s.events
    const sampled = utcNanos(s.sampled_at)
    if (!group || !Array.isArray(group.items) || group.items.length > 100 || typeof group.limited !== 'boolean' ||
        since === undefined || end === undefined || sampled === undefined) {
      incomplete = true
      continue
    }
    const links = new Set(s.links.filter(l => !l.observer_server && s.node_id !== l.target).map(l => l.target))
    coverage++
    if (group.limited) limited.push(s.agent_id)
    for (const e of group.items) {
      const stamp = utcNanos(e?.at)
      if (stamp === undefined || stamp >= end || stamp > sampled || !links.has(e.target) || !verified(e,s)) {
        incomplete = true
        continue
      }
      // Authorization rechecks can finish just after the SQL window.
      if (stamp < since) continue
      const direction = JSON.stringify([s.node_id, e.target])
      const key = JSON.stringify([s.agent_id, direction, stamp.toString(), e.event, e.previous, e.current, e.method, e.previous_relay, e.current_relay])
      const old = rows.get(key)
      if (old) old.occurrences++
      else rows.set(key, { key, stamp, direction, writer: s, evidence:e, occurrences:1,
        from:names.get(s.node_id) ?? s.node_id, to:names.get(e.target) ?? e.target, url:networkURL(s,e.target) })
    }
  }
  const entries = [...rows.values()].sort((a,b) => a.stamp === b.stamp ? a.key.localeCompare(b.key) : a.stamp < b.stamp ? 1 : -1)
  return { entries, limited, expired, silent, coverage, incomplete }
}
export type Entry = ReturnType<typeof activity>['entries'][number]
export function activitiesIn(list: Entry[], filter: { term: string; writer: string; kind: string; severity: string; direction: string }) {
  const term = filter.term.trim().toLowerCase()
  return list.filter(row => (!filter.kind || row.evidence.event === filter.kind) &&
    (!filter.severity || row.evidence.severity === filter.severity) &&
    (!filter.writer || row.writer.agent_id === filter.writer) &&
    (!filter.direction || row.direction === filter.direction) &&
    (!term || [row.from,row.to,row.writer.node_id,row.evidence.target].some(text => text.toLowerCase().includes(term))))
}
