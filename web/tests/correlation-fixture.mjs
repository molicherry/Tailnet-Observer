// Synthetic browser rendering and validation only. The Go HTTP tests use
// real grant checks, the Full cursor and the SQLite projection separately.
export const full = 'fc-' + 'a'.repeat(32)
export function evidenceSnapshot(now, selected = true) {
  const stamp = s => new Date(now + s * 1000).toISOString()
  const first = { node_id: 'desk', machine_name: 'Desk', primary: false, registered: true, agent_id: full, instance_id: 'loader',
    mode: 'agent-full', sampled_at: stamp(-2), fresh_until: stamp(58), reporting_until: stamp(89) }
  const remote = { node_id: 'remote', machine_name: 'Studio', primary: true, registered: true, agent_id: 'agent-test', instance_id: 'main',
    mode: 'agent-lite', sampled_at: stamp(-230), fresh_until: stamp(-170), reporting_until: stamp(-140) }
  const source = selected ? first : remote
  const collector = { ...source, received_at: stamp(selected ? -1 : -230), cache: 'empty', lifecycle: 'running',
    hostname: source.machine_name, os: 'linux', probe_mode: 'passive', ips: [], can_read_path: true }
  const links = selected ? ['remote', 'other'].map((target, i) => ({ target, machine_name: i ? 'Office' : 'Studio', ips: [],
    activity: 'active', source: 'observed', path: 'derp', confidence: 'high', core: true, traffic_purpose: 'business',
    observed_at: stamp(-2), path_until: stamp(58), observer_server: false })) : []
  const common = { source: first.node_id, end: first.sampled_at, until: first.fresh_until }
  const group = { ...common, rule: 'R01', action: 'compare_local_network', confidence: 'medium',
    missing: ['udp','interface','reverse_path','selection_reason'], start: stamp(-92),
    evidence: links.map((l, i) => ({ target: l.target, field: 'active_fallback', start: stamp(-92 + 30*i), first_relay: stamp(-62 + 30*i) })) }
  const silent = { ...common, rule: 'R10', action: 'inspect_reporting', confidence: 'low',
    missing: ['agent_state','report_path','clock_offset'], start: remote.reporting_until,
    evidence: [{ field: 'receive_sequence', target: remote.node_id, start: stamp(-32) }] }
  return { collector, links, roster: { sources: [remote, first] }, server_time: stamp(0),
    diagnostics: { version: 'lite-1', state: selected ? 'observed' : 'report_silent', findings: [] },
    correlations: selected ? { version: 'links-1', state: 'observed', at: stamp(0), findings: [group, silent] } : undefined }
}
