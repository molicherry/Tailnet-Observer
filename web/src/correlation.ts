import type { Link, Snapshot } from './model.ts'

interface Observation {
  target: string
  field: 'active_fallback' | 'receive_sequence' | 'receive_heartbeat'
  start: string
  first_relay?: string
}

interface Finding {
  rule: 'R01' | 'R10'
  source: string
  start: string
  end: string
  until: string
  evidence: Observation[]
  confidence: 'medium' | 'low'
  missing: string[]
  action: 'compare_local_network' | 'inspect_reporting'
}

export interface Correlations {
  version: 'links-1'
  state: 'observed' | 'check_clock'
  at: string
  findings: Finding[]
}

function instant(value?: string | null) {
  return typeof value === 'string' && /^\d{4}-\d{2}-\d{2}T\d\d:\d\d:\d\d(\.\d{1,9})?Z$/.test(value) ? Date.parse(value) : NaN
}

function missing(need: string[], actual: string[]) {
  return Array.isArray(actual) && actual.length === need.length && need.every(key => actual.includes(key))
}

// Repeat all scope, deadline, and direction checks expressible from the
// browser projection. Counters and raw journal entries stay on the server.
export function currentCorrelations(snapshot: Snapshot, now: number): Correlations | undefined {
  const result = snapshot.correlations, c = snapshot.collector
  const sources = snapshot.roster?.sources
  const received = instant(snapshot.server_time)
  const sample = instant(c?.sampled_at), fresh = instant(c?.fresh_until), reporting = instant(c?.reporting_until)
  if (!result || !c || !Array.isArray(sources) || !Array.isArray(snapshot.links) || !Number.isFinite(now) ||
    c.mode !== 'agent-full' || !/^fc-[0-9a-f]{32}$/.test(c.agent_id) || c.key_expired ||
    sources.filter(s => s.agent_id === c.agent_id && s.instance_id === c.instance_id && s.node_id === c.node_id && s.registered && !s.local).length !== 1 ||
    !(sample <= received && instant(c.received_at) <= received && received <= now && now < fresh && now < reporting && fresh <= sample + 60000) ||
    (c.key_expiry && !(instant(c.key_expiry) > now)) ||
    result.version !== 'links-1' || result.at !== snapshot.server_time || !['observed', 'check_clock'].includes(result.state) ||
    !Array.isArray(result.findings) || result.findings.length > 1024) return
  const links = new Map<string, Link>()
  for (const l of snapshot.links) {
    if (!l.core || l.target === c.node_id || !l.target || l.observer_server || l.host_receiver ||
      l.traffic_purpose !== 'business' || l.key_expired || l.source !== 'observed' || l.activity !== 'active' ||
      !['direct_ipv4', 'direct_ipv6', 'derp', 'peer_relay'].includes(l.path) ||
      l.observed_at !== c.sampled_at || (l.key_expiry && !(instant(l.key_expiry) > now))) continue
    if (links.has(l.target)) return
    links.set(l.target, l)
  }
  const seen = new Set<string>()
  const findings: Finding[] = []
  for (const item of result.findings) {
    const until = instant(item?.until), start = instant(item?.start)
    if (!item || !(start < sample && received < until && until <= Math.min(fresh, reporting)) ||
      item.source !== c.node_id || item.end !== c.sampled_at || !Array.isArray(item.evidence) ||
      item.evidence.length < 1 || item.evidence.length > 512) return
    if (until <= now) continue
    const rows = item.evidence
    for (const e of rows) {
      const link = links.get(e?.target)
      const key = item.rule + '/' + e?.target
      if (!e || !link || !(instant(link.path_until) >= until && instant(e.start) < sample) || seen.has(key)) return
      seen.add(key)
    }
    if (item.rule === 'R01') {
      if (item.confidence !== 'medium' || item.action !== 'compare_local_network' ||
        !missing(['udp', 'interface', 'reverse_path', 'selection_reason'], item.missing) ||
        rows.length < 2 || start < received - 300000 || Math.min(...rows.map(e => instant(e.start))) !== start) return
      const times = rows.map(e => instant(e.first_relay))
      if (!rows.every((e, i) => e.field === 'active_fallback' && links.get(e.target)?.path === 'derp' &&
        times[i] > instant(e.start) && times[i] - instant(e.start) < 60000 && sample - times[i] >= 30000) ||
        Math.max(...times) - Math.min(...times) > 30000) return
    } else if (item.rule === 'R10') {
      const [row] = rows
      const writers = sources.filter(s => s.node_id === row.target)
      if (item.confidence !== 'low' || item.action !== 'inspect_reporting' ||
        !missing(['agent_state', 'report_path', 'clock_offset'], item.missing) ||
        rows.length !== 1 || writers.length !== 1 || !writers[0].registered || writers[0].local ||
        !writers[0].agent_id || writers[0].agent_id === c.agent_id || !writers[0].instance_id ||
        writers[0].reporting_until !== item.start || !(instant(writers[0].sampled_at) < start) ||
        row.first_relay !== undefined || !['receive_sequence', 'receive_heartbeat'].includes(row.field) ||
        !(instant(row.start) - start > 30000 && sample - instant(row.start) < 60000)) return
    } else return
    findings.push(item)
  }
  return { ...result, findings }
}
