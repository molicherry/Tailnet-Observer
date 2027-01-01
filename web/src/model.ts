import { ui } from './locale.ts'
import { observerVersion, relayed, relayName, withRelay } from '../../ui/observer.ts'
import { display } from './preferences.ts'
export type Activity = 'active' | 'idle' | 'unknown'
export type PathKind = 'direct_ipv4' | 'direct_ipv6' | 'peer_relay' | 'derp' | 'unknown'
type Mode = 'agent-lite' | 'agent-full' | 'agent-embedded'
export function modeName(source?: { agent_id: string; mode?: Mode } | null) {
  if (source?.mode === 'agent-embedded' || /^ec-[a-f0-9]{32}$/.test(source?.agent_id ?? '')) return 'Embedded'
  return source?.mode === 'agent-full' || /^fc-[a-f0-9]{32}$/.test(source?.agent_id ?? '') ? 'Full' : 'Lite'
}
export type Cache = 'empty' | 'buffering' | 'degraded_dropped' | ''

interface Presence {
  machine_name?: string
  online?: boolean
  key_expired?: boolean
  key_expiry?: string
}

export interface Collector extends Presence {
  sample_seconds?: number
  probe_mode?: 'passive' | 'adaptive' | 'survey'
  underlay?: { sampled_at: string; total_dials: number; failed_dials: number }
  mode?: Mode
  agent_id: string
  instance_id: string
  node_id: string
  hostname: string
  os: string
  ips: string[]
  sampled_at: string | null
  received_at: string | null
  fresh_until: string | null
  reporting_until: string | null
  cache: Cache
  can_read_path: boolean
  lifecycle: 'running' | 'unknown'
}

export function probeLabel(c?: Collector | null): string {
  if (c?.probe_mode === 'passive') return ui('被动采集')
  if (c?.probe_mode === 'adaptive' || c?.probe_mode === 'survey') return ui('已启用本机探测')
  return ui('探测模式未知')
}

export interface Comparison {
  comparable: boolean
  outcome?: 'single_observed' | 'dual_corroborated' | 'conflict'
  preferred?: string
  observations: { agent: string; mode: Mode; path: PathKind; relay_name?: string; observed_at: string | null; path_until: string | null }[]
}

export interface Direction {
  relay_name?: string
  core?: boolean
  selection?: Comparison
  activity: Activity
  path: PathKind
  confidence: 'high' | 'medium' | 'unknown'
  observed_at: string | null
  path_until: string | null
}

interface Reverse extends Direction {
  mode?: Mode
  target: string
  evidence: 'observed' | 'unknown'
}

export interface Link extends Presence, Direction {
  target: string
  ips: string[]
  observer_server: boolean
  host_receiver?: boolean
  traffic_purpose?: 'business' | 'monitoring' | 'mixed'
  source: 'observed' | 'unknown'
  reverse?: Reverse
}

interface ReceiptEstimate {
  measured_at: string
  evaluated_at: string
  until: string
  clock_offset_ms: number
  clock_uncertainty_ms: number
}

interface Delivery {
  received_at: string
  delivery_delay_ms?: number
  clock?: ReceiptEstimate
  cache?: Cache
  clock_warning?: boolean
  event_gap?: boolean
  queue?: { pending: number; discarded: number; sample_failures: number }
}

export interface Source {
  delivery?: Delivery
  client_version?: string
  sample_seconds?: number
  mode?: Mode
  agent_id: string
  instance_id: string
  node_id: string
  machine_name?: string
  local?: boolean
  registered: boolean
  sampled_at: string | null
  fresh_until: string | null
  reporting_until: string | null
}

// The server projects these UTC instants for this receipt only. Advance
// uncertainty from the projection time, never age the same interval twice.
function receiptTime(value: unknown): number {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}T\d\d:\d\d:\d\d(\.\d{1,9})?Z$/.test(value)) return NaN
  const t = Date.parse(value)
  return Number.isFinite(t) && new Date(t).toISOString().slice(0, 19) === value.slice(0, 19) ? t : NaN
}

function recentClock(d: Delivery, now: number) {
  const c = d.clock
  if (!c || !Number.isFinite(now)) return
  const measured = receiptTime(c.measured_at), evaluated = receiptTime(c.evaluated_at)
  const received = receiptTime(d.received_at), until = receiptTime(c.until)
  const offset = c.clock_offset_ms, uncertainty = c.clock_uncertainty_ms
  if (!(measured <= received && received <= evaluated && evaluated <= now && now < until &&
        until - measured === 90000 && Number.isFinite(offset) && Math.abs(offset) <= 9.23e12 &&
        Number.isFinite(uncertainty) && uncertainty >= 1 && uncertainty <= 30010)) return
  return { measuredAt: c.measured_at, offset, uncertainty: uncertainty + (now - evaluated) * 0.0001 }
}

// The cache flag belongs to collection time. The optional counters belong
// to the send attempt associated with this receipt, never a live queue poll.
export function deliveryEvidence(s: Source, now: number) {
  const d = s.delivery
  const stamp = (value: string | null) => typeof value === 'string' && Number.isFinite(Date.parse(value))
  if (!s.registered || !d || !stamp(d.received_at)) return
  const q = d.queue
  const queue = q && [q.pending, q.discarded, q.sample_failures].every(n =>
    Number.isSafeInteger(n) && n >= 0 && n <= 0xffffffff) ? q : undefined
  const stale = !current(s.reporting_until, now)
  const sample = stamp(s.sampled_at) ? s.sampled_at : null
  const cache = d.cache === 'empty' || d.cache === 'buffering' || d.cache === 'degraded_dropped' ? d.cache : ''
  const lag = d.delivery_delay_ms
  // The transport may have sub-millisecond precision. Preserve real zero
  // and negative samples. Do not infer missing lag from the clock estimate.
  const delayMS = sample && typeof lag === 'number' && Number.isFinite(lag) &&
    Math.abs(receiptTime(d.received_at) - receiptTime(sample) - lag) <= 1 ? lag : undefined
  const clock = !stale && sample ? recentClock(d, now) : undefined
  return {
    clock, delayMS, queue, stale, received: d.received_at, sample, cache: caches[cache],
    delayed: !stale && !!sample && !current(s.fresh_until, now),
    clockWarning: d.clock_warning === true || !!clock && (Math.abs(clock.offset) > 30000 || clock.uncertainty > 5000),
    eventGap: d.event_gap === true,
  }
}

export function samplingPeriod(source: Source | Collector) {
  const n = source.sample_seconds
  if (!source.sampled_at || modeName(source) === 'Embedded' || (n !== 10 && n !== 15 && n !== 30)) return ''
  return n + ' ' + ui('秒')
}

export function clientVersion(source: Source, now: number) {
  if (!source.sampled_at) return ui('等待首报')
  const v = observerVersion(source.client_version)
  if (!v) return ui('未上报')
  return current(source.fresh_until, now) ? v : v + ' · ' + ui('上次上报')
}

export interface Application {
  agent_id: string
  node_id: string
  requested_at: string
  expires_at: string
}

export interface JoinTarget {
  server_ip: string
  server_node_id: string
  server_url: string
  tailnet_id: string
}

export interface Roster {
  can_replace?: boolean
  server_version?: string
  sources: Source[]
  pending?: Application[]
  target?: JoinTarget
}

export interface Finding {
  version: string
  rule: string
  source: string
  target: string
  monitor?: boolean
  start: string
  end: string
  until?: string
  evidence: { field: string; at: string }[]
  missing: string[]
  confidence: string
  action: string
}

export interface Diagnosis {
  version: string
  state: 'waiting' | 'observed' | 'sample_stale' | 'report_silent' | 'check_clock'
  at: string
  findings: Finding[]
  missing: string[]
}

export interface Snapshot {
  overview?: import('./network').NetworkSnapshot
  diagnostics?: Diagnosis
  correlations?: import('./correlation').Correlations
  server_time: string
  collector: Collector | null
  links: Link[]
  roster?: Roster
}

export interface NodeRow {
  id: string
  name: string
  ips: string[]
  link: Link | null
  source?: Source
  managed: boolean
  sourceFresh: boolean
  connection: 'online' | 'offline' | 'unknown'
  keyExpired: boolean
  keyExpiry: string | null
  hostname?: string
}

export const connections = { get online() { return ui('在线') }, get offline() { return ui('离线') }, get unknown() { return ui('状态未知') } }

function presence(p: Presence, fresh: boolean): Pick<NodeRow, 'connection' | 'keyExpired' | 'keyExpiry'> {
  const online = fresh ? p.online : undefined
  return {
    connection: online === true ? 'online' : online === false ? 'offline' : 'unknown',
    keyExpired: fresh && p.key_expired === true,
    keyExpiry: fresh && p.key_expiry && Number.isFinite(Date.parse(p.key_expiry)) ? p.key_expiry : null,
  }
}

export function statusCounts(nodes: NodeRow[]) {
  const counts = { online: 0, offline: 0, unknown: 0, expired: 0, expiryKnown: 0 }
  for (const node of nodes) {
    counts[node.connection]++
    if (node.keyExpired) counts.expired++
    if (node.keyExpired || node.keyExpiry) counts.expiryKnown++
  }
  return counts
}

export const paths = {
  direct_ipv4: { get label() { return ui('直连 IPv4') }, color: '#159668', tone: 'green' },
  direct_ipv6: { get label() { return ui('直连 IPv6') }, color: '#65bdac', tone: 'green' },
  peer_relay: { label: 'Peer Relay', color: '#8466ce', tone: 'purple' },
  derp: { label: 'DERP', color: '#cf7d33', tone: 'amber' },
  unknown: { get label() { return ui('未知路径') }, color: '#bbc8d1', tone: 'gray' },
} as const

export function pathLabel(path: PathKind, name?: string) {
  return withRelay(paths[path].label, path, name)
}

export function pathTitle(path: PathKind, name?: string) {
  return relayed(path) && !relayName(path, name) ? paths[path].label + ' · ' + ui('中继名称未确认') : pathLabel(path, name)
}

export const activities = { get active() { return ui('活跃') }, get idle() { return ui('空闲') }, get unknown() { return ui('未知') } }
export const caches = { get empty() { return ui('空') }, get buffering() { return ui('缓冲中') }, get degraded_dropped() { return ui('可能有缺口') }, get ''() { return ui('未上报') } }

export function timeText(iso?: string | null, full = false): string {
  if (!iso) return ui('未观测')
  const dt = new Date(iso)
  const parts = [dt.getHours(), dt.getMinutes(), dt.getSeconds()].map(n => String(n).padStart(2, '0'))
  return (full ? dt.toLocaleDateString(display.locale) + ' ' : '') + parts.join(':')
}

export function age(iso: string | null, now: number): string {
  if (!iso) return ui('未观测')
  const seconds = Math.floor((now - Date.parse(iso)) / 1000)
  if (seconds < -1) return ui('采样时间超前')
  if (seconds < 1) return ui('刚刚')
  if (seconds < 60) return seconds + ui(' 秒前')
  if (seconds < 3600) return Math.floor(seconds / 60) + ui(' 分钟前')
  if (seconds < 86400) return Math.floor(seconds / 3600) + ui(' 小时前')
  return Math.floor(seconds / 86400) + ui(' 天前')
}

export function percent(n: number, total: number): string {
  if (!total) return '—'
  return (100 * n / total).toLocaleString(display.locale, { maximumFractionDigits: 1 }) + '%'
}

export function nodeUrl(id: string): string {
  return '#nodes/' + encodeURIComponent(id)
}

export function current(until: string | null | undefined, now: number): boolean {
  return !!until && Date.parse(until) > now
}

export function sourceState(source: Source, now: number) {
  if (!source.registered) return ui('等待注册')
  if (!source.reporting_until) return ui('等待首报')
  if (!current(source.reporting_until, now)) return ui('采集器失联')
  if (!current(source.fresh_until, now)) return ui('采样已过期')
  return ui('上报正常')
}

// Age each observation even if refresh has stopped. The server alone
// decides comparability and preference. Never merge the actual counters.
function compare(selection: Comparison | undefined, now: number): Comparison | undefined {
  if (!selection || !Array.isArray(selection.observations) || selection.observations.length !== 2) return
  const observations = selection.observations.map(o => current(o.path_until, now) && o.observed_at ? o :
    { ...o, relay_name: undefined, observed_at: null, path_until: null, path: 'unknown' as const })
  const live = observations.filter(o => o.observed_at)
  if (!selection.comparable || !live.length) return { comparable: selection.comparable, observations }
  if (live.length === 1) return { comparable: true, observations, outcome: 'single_observed', preferred: live[0]!.agent }
  return { ...selection, observations }
}

function projectReverse(link: Link, source: Source | undefined, self: string | undefined, now: number) {
  const reverse = link.reverse
  if (!source?.registered || !self || !reverse || reverse.target !== self || link.observer_server && !(link.host_receiver && source.local)) return
  const fresh = current(source.fresh_until, now)
  const selection = compare(reverse.selection, now)
  if (fresh && reverse.activity === 'active' && reverse.evidence === 'observed' && current(reverse.path_until, now)) return { ...reverse, selection }
  return { ...reverse, selection, activity: fresh ? reverse.activity : 'unknown', path: 'unknown', relay_name: undefined, evidence: 'unknown',
    confidence: 'unknown', observed_at: null, path_until: null } satisfies Reverse
}

// No browser wall-clock assumptions. The caller supplies an advancing estimate
// of server time. A paused or failed fetch cannot keep a path fresh.
export function project(snapshot: Snapshot, now: number) {
  const c = snapshot.collector
  const roster = snapshot.roster
  const sources = new Map<string, Source>()
  const byMode = new Map<string, Source>()
  for (const s of roster?.sources ?? []) {
    const previous = sources.get(s.node_id)
    const rank = (x: Source) => x.registered ? current(x.fresh_until, now) ? 2 : 1 : 0
    if (!previous || rank(s) > rank(previous)) sources.set(s.node_id, s)
    byMode.set(modeName(s) + '/' + s.node_id, s)
  }
  const mode = modeName(c)
  const peerSource = (l: Link) => l.reverse
    ? byMode.get((l.reverse.mode === 'agent-embedded' ? 'Embedded/' : l.reverse.core ? 'Full/' : 'Lite/') + l.target)
    : sources.get(l.target)
  const fresh = current(c?.fresh_until, now)
  const u = c?.underlay
  const underlay = fresh && mode === 'Embedded' && u && u.sampled_at === c?.sampled_at &&
    Number.isSafeInteger(u.total_dials) && Number.isSafeInteger(u.failed_dials) &&
    u.failed_dials >= 0 && u.total_dials >= u.failed_dials ? u : undefined
  const stale = !!c?.sampled_at && !fresh
  const reporting = !c?.received_at ? 'unknown' : current(c.reporting_until, now) ? 'healthy' : 'unavailable'
  const collectorName = c?.machine_name || c?.hostname || c?.node_id || ui('未接入')
  const nodes: NodeRow[] = c ? [{ id: c.node_id, name: collectorName, hostname: c.hostname,
    managed: true, source: byMode.get(mode + '/' + c.node_id), sourceFresh: fresh,
    ips: c.ips, link: null, ...presence(c, fresh) }] : []
  const links = snapshot.links.map((link): Link => {
    const reverse = projectReverse(link, peerSource(link), c?.node_id, now)
    const selection = compare(link.selection, now)
    const active = fresh && link.activity === 'active'
    if (active && link.source === 'observed' && current(link.path_until, now)) return { ...link, reverse, selection }
    return { ...link, reverse, selection, activity: fresh ? link.activity : 'unknown', path: 'unknown', relay_name: undefined, source: 'unknown',
      confidence: 'unknown', observed_at: null, path_until: null }
  })
  for (const l of links) {
    const source = l.observer_server && !l.host_receiver ? undefined : peerSource(l)
    nodes.push({ id: l.target, name: l.machine_name || source?.machine_name || (l.observer_server && !l.host_receiver ? 'Observer Server' : l.target),
      source, managed: !!source?.registered, sourceFresh: !!source?.registered && current(source.fresh_until, now),
      ips: l.ips, link: l, ...presence(l, fresh) })
  }
  const business = links.filter(l => !l.observer_server && l.traffic_purpose !== 'mixed')
  const local = !!nodes[0]?.source?.local
  const directions = local ? links.filter(l => l.traffic_purpose === 'mixed') : business
  const active = directions.filter(l => l.activity === 'active')
  const known = active.filter(l => l.path !== 'unknown').length
  const groups = (Object.keys(paths) as PathKind[]).filter(key => key !== 'derp' || mode !== 'Lite').map(key => ({
    ...paths[key], key, count: active.filter(l => l.path === key).length,
  }))
  const priority = { active: 0, unknown: 1, idle: 2 }
  const preview = nodes.slice(1).filter(n => !n.link?.observer_server && (local || n.link?.traffic_purpose !== 'mixed'))
    .sort((a, b) => priority[a.link!.activity] - priority[b.link!.activity]).slice(0, 5)
  const warnings: string[] = []
  if (!c && snapshot.roster?.sources.length === 0) warnings.push(ui('暂无已授权的采集器。'))
  else if (!c) warnings.push(ui('当前采集器尚未注册。请在对应设备上启动已批准的采集器。'))
  else if (!c.sampled_at) warnings.push(ui('缺少有效采样时间，暂时无法判断当前链路。'))
  else if (stale) warnings.push(ui('快照已过期，已停止统计当前路径。节点列表保留上次可见的设备。'))
  if (reporting === 'unavailable') warnings.push(ui('90 秒未收到有效上报。采集器失联，VPN 状态未知。'))
  if (c?.cache === 'degraded_dropped') warnings.push(ui('采样或缓存可能存在缺口。请单独查看链路丢包指标。'))
  if (c?.cache === 'buffering') warnings.push(ui('采样时有待补传数据，请留意接收时间。'))
  const diagnosis = snapshot.diagnostics?.version === 'lite-1' ? snapshot.diagnostics : undefined
  const evidence = new Map(nodes.filter(n => n.keyExpired).map(n => [n.id, n]))
  const findings = fresh && diagnosis?.state === 'observed' ? diagnosis.findings.filter(f =>
    f.version === diagnosis.version && f.rule === 'R15' && f.source === c?.node_id && evidence.has(f.target) &&
    current(f.until, now) && f.evidence.some(e => e.field === 'key_expired' && e.at === c?.sampled_at)) : []
  return { c, mode, underlay, nodes, links, business, local, directions, active, known, groups, preview, warnings, collectorName, fresh, stale, diagnosis, findings,
    counts: statusCounts(nodes), roster, managed: nodes.filter(n => n.managed).length,
    covered: nodes.filter(n => {
      const anySource = sources.get(n.id)
      return n.sourceFresh || (!!anySource?.registered && current(anySource.fresh_until, now))
    }).length,
    pending: roster?.pending?.filter(p => current(p.expires_at, now)) ?? [],
    freshness: fresh ? ui('新鲜') : stale ? ui('已过期') : ui('缺失'), reporting, now }
}

export type View = ReturnType<typeof project>

const byName = new Intl.Collator('en', { numeric: true, sensitivity: 'base' })

export function filterNodes(nodes: NodeRow[], query: string, scope: string, kind: string) {
  const term = query.toLowerCase().trim()
  return nodes.filter(n => {
    const l = n.link
    if (scope === 'managed' && !n.managed || scope === 'peer' && n.managed) return false
    if (kind === 'unknown' && l?.activity === 'idle') return false
    if (kind && (!l || ![l.activity, l.path, l.observer_server ? 'monitor' : ''].includes(kind))) return false
    return [n.name, n.id, n.hostname || '', l?.observer_server ? 'Observer Server' : '', ...n.ips]
      .some(value => value.toLowerCase().includes(term))
  }).sort((a, b) => Number(!!a.link) - Number(!!b.link) ||
    byName.compare(a.name, b.name) || byName.compare(a.id, b.id))
}

export function filterStatus(nodes: NodeRow[], connection: NodeRow['connection'] | '', expiredOnly: boolean) {
  return nodes.filter(n => (!connection || n.connection === connection) && (!expiredOnly || n.keyExpired))
}
