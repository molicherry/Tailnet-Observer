import type { Activity, Direction, PathKind, Source } from './model'
import { modeName, pathTitle } from './model.ts'
import { relayName } from '../../ui/observer.ts'
import { ui } from './locale.ts'
import { confirmedQuality, type Quality } from './quality.ts'

interface Presence { online?: boolean; key_expired?: boolean; key_expiry?: string }
export type Purpose = 'business' | 'monitoring' | 'mixed'
export type Usage = { purpose: Purpose; directions: number; measured: number; traffic?: Quality['traffic'] }
export type Payload = { start: string; end: string; last: string; bytes: string; requests: number }
interface Reading {
  relay_name?: string
  presence?: Presence
  quality?: Quality
  target: string
  machine_name?: string
  observer_server?: boolean
  traffic_purpose?: Purpose
  activity: Activity
  path: PathKind
  confidence: Direction['confidence']
  observed_at?: string
  path_until?: string
}
export interface NetworkSnapshot {
  receiver_mode?: 'host' | 'standalone'
  server_time: string
  managed: boolean
  sources: (Source & { links: Reading[]; presence?: Presence; usage?: Usage[]; reports?: Payload; events?: { items: import('./activity').Evidence[]; limited: boolean } })[]
}
export interface Vertex {
  connection: 'online' | 'offline' | 'unknown' | 'conflict'
  keyExpired: boolean
  status: 'online' | 'offline' | 'expired' | 'conflict' | 'unknown'
  id: string
  name: string
  collectors: Source[]
  monitor: boolean
  hostReceiver?: boolean
  duplicate: boolean
}
export function vertexRole(node: Vertex) {
  if (node.hostReceiver) return ui('宿主机兼接收端')
  if (node.collectors.length) return node.collectors.length + ui(' 个采集器')
  return node.monitor ? ui('监控服务') : ui('仅对端')
}
export interface Report extends Direction {
  quality?: Quality
  source: Source
  fresh: boolean
}
export interface Edge {
  purpose: Purpose
  id: string
  from: Vertex
  to: Vertex
  reports: Report[]
  active: boolean
  different: boolean
  path: PathKind
}
export interface Network {
  nodes: Vertex[]
  edges: Edge[]
  fresh: number
}
export type Filter = 'all' | 'active' | 'idle' | 'unknown'
export function edgePath(edge: Edge) {
  if (!edge.active) return edge.reports.some(r => r.fresh && r.activity === 'idle') ? ui('空闲') : ui('未观测')
  const reports = edge.reports.filter(r => r.activity === 'active' && r.path !== 'unknown')
  const labels = [...new Set(reports.map(r => pathTitle(r.path, r.relay_name)))]
  return labels.length ? labels.join(' / ') : pathTitle('unknown')
}
export const networkURL = (source: Source, peer: string) =>
  '#topology/' + (source.primary ? 'primary' : encodeURIComponent(source.agent_id)) + '/' + encodeURIComponent(peer)

const order = new Intl.Collator('en', { numeric: true, sensitivity: 'base' })
const after = (t: string | null | undefined, now: number) => !!t && Date.parse(t) > now
const byName = (a: Vertex, b: Vertex) => order.compare(a.name, b.name) || a.id.localeCompare(b.id)

// Rebuild the graph only when an observation actually expires, including
// while auto-refresh is paused. Never use the browser's wall clock directly.
export function expirations(data: NetworkSnapshot) {
  const times = new Set<number>([Date.parse(data.server_time)])
  for (const s of data.sources) {
    if (s.reporting_until) times.add(Date.parse(s.reporting_until))
    if (s.fresh_until) times.add(Date.parse(s.fresh_until))
    if (s.presence?.key_expiry) times.add(Date.parse(s.presence.key_expiry))
    for (const l of s.links) {
      if (l.path_until) times.add(Date.parse(l.path_until))
      if (l.presence?.key_expiry) times.add(Date.parse(l.presence.key_expiry))
    }
  }
  return [...times].filter(Number.isFinite).sort((a, b) => b - a)
}

// A direction is keyed by the ordered pair of stable IDs. Keep every
// observation (including ones with no current path) tied to its own writer.
export function projectNetwork(data: NetworkSnapshot, now: number): Network {
  const nodes = new Map<string, Vertex>()
  const labels = new Map<string, number>()
  const edges = new Map<string, Edge>()
  let fresh = 0
  function vertex(id: string, label: string | undefined, rank: number, p?: Presence) {
    let v = nodes.get(id)
    if (!v) {
      v = { id, name: id, collectors: [], monitor: false, duplicate: false, status: 'unknown', connection: 'unknown', keyExpired: false }
      nodes.set(id, v)
    }
    if (label && rank > (labels.get(id) ?? -1)) {
      v.name = label
      labels.set(id, rank)
    }
    // A device can be offline AND have an expired key. Keep the two
    // dimensions independent, even when multiple collectors saw it.
    if (typeof p?.online === 'boolean') {
      const observed = p.online ? 'online' : 'offline'
      v.connection = v.connection === 'unknown' || v.connection === observed ? observed : 'conflict'
    }
    const status = p?.key_expired || p?.key_expiry && Date.parse(p.key_expiry) <= now
      ? 'expired' : p?.online === true ? 'online' : p?.online === false ? 'offline' : 'unknown'
    if (status === 'expired') v.keyExpired = true
    if (status !== 'unknown') v.status = v.status === 'unknown' || v.status === status ? status : 'conflict'
    return v
  }
  for (const source of data.sources) {
    const live = source.registered && after(source.fresh_until, now)
    if (live) fresh++
    const from = vertex(source.node_id, source.machine_name, live ? 3 : 1, live ? source.presence : undefined)
    from.collectors.push(source)
    if (source.local && data.receiver_mode === 'host') {
      from.monitor = true
      from.hostReceiver = true
    }
    if (!source.registered) continue
    for (const l of source.links) {
      const to = vertex(l.target, l.machine_name, live ? 2 : 0, live ? l.presence : undefined)
      if (l.observer_server) {
        to.monitor = true
        if (data.receiver_mode === 'host') to.hostReceiver = true
      }
      const id = from.id + '/' + to.id
      let edge = edges.get(id)
      if (!edge) {
        edge = { id, from, to, reports: [], active: false, different: false, path: 'unknown', purpose: l.traffic_purpose ?? 'business' }
        edges.set(id, edge)
      }
      const activity = live ? l.activity : 'unknown'
      const current = activity === 'active' && l.path !== 'unknown' && !!l.observed_at && after(l.path_until, now)
      edge.reports.push({
        quality: live ? confirmedQuality(l.quality, modeName(source), source.sampled_at, l.observer_server) : undefined,
        source, fresh: live, activity, path: current ? l.path : 'unknown',
        relay_name: current && modeName(source) === 'Full' ? relayName(l.path, l.relay_name) || undefined : undefined,
        confidence: current ? l.confidence : 'unknown',
        observed_at: current ? l.observed_at! : null, path_until: current ? l.path_until! : null,
      })
      if (activity === 'active') edge.active = true
      if (current) {
        if (edge.path !== 'unknown' && edge.path !== l.path) edge.different = true
        edge.path = l.path
      }
    }
  }
  const names = new Map<string, Vertex>()
  for (const v of nodes.values()) {
    const name = v.name.toLowerCase()
    const previous = names.get(name)
    if (previous) v.duplicate = previous.duplicate = true
    names.set(name, v)
  }
  for (const e of edges.values()) {
    if (e.from.hostReceiver || e.to.hostReceiver) e.purpose = 'mixed'
    else if (e.from.monitor || e.to.monitor) e.purpose = 'monitoring'
    if (e.different) e.path = 'unknown'
  }
  const sorted = [...edges.values()].sort((a, b) => Number(a.purpose !== 'business') - Number(b.purpose !== 'business') ||
    Number(b.active) - Number(a.active) || byName(a.from, b.from) || byName(a.to, b.to))
  return { nodes: [...nodes.values()].sort(byName), edges: sorted, fresh }
}

export function filterNetwork(network: Network, query: string, scope: Filter, monitor: boolean) {
  const text = query.trim().toLowerCase()
  const matches = (v: Vertex) => v.name.toLowerCase().includes(text) || v.id.toLowerCase().includes(text)
  const edges = network.edges.filter(e => (monitor || e.purpose === 'business') &&
    (scope === 'all' || e.reports.some(report => report.activity === scope)) &&
    (!text || matches(e.from) || matches(e.to)))
  const visible = new Set<Vertex>()
  for (const e of edges) {
    visible.add(e.from)
    visible.add(e.to)
  }
  // Keep even an approved source waiting for its first sample, without
  // inventing a connection to the server or to another collector.
  const nodes = network.nodes.filter(v => visible.has(v) || (scope === 'all' && v.collectors.length && matches(v)))
  return { edges, nodes }
}
