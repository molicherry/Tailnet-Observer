import { modeName, type Application, type JoinTarget, type Roster, type Source } from './model.ts'
import { enrollmentID, sourceID } from './source.ts'

// Match the unique active grant in storage. A signed-in device can have
// different modes. Machine names and freshness cannot identify a grant.
export function activeGrant(request: Application, sources: readonly Source[]): Source | undefined {
  if (!request.node_id || !enrollmentID(request.agent_id)) return
  return sources.find(s => s.node_id === request.node_id && s.agent_id !== request.agent_id &&
    sourceID(s.agent_id) && (enrollmentID(s.agent_id) || sourceID(s.instance_id)) &&
    modeName(s) === modeName(request))
}

export type Replacement = { node_id: string; previous_agent_id: string }

// Bind the action to the previous grant the administrator actually saw.
// Never pick another grant if the view changes while the action is in progress.
export function replacementFor(item: Application, roster?: Roster): Replacement | undefined {
  if (roster?.can_replace !== true || item.node_id === roster.target?.server_node_id) return
  const match = activeGrant(item, roster.sources)
  if (!match || match.local || roster.sources.some(s => s !== match &&
    s.node_id === match.node_id && modeName(s) === modeName(match))) return
  return { node_id: item.node_id, previous_agent_id: match.agent_id }
}

const stableID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/
const dns = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/

// Only produce a command for canonical private endpoints. User-controlled
// labels and telemetry never enter either shell's argument list.
export function joinCommand(target: JoinTarget | undefined, windows: boolean, full = false,
  step: 'join' | 'stage' | 'apply' | 'rollback' = 'join') {
  if (!target || !stableID.test(target.server_node_id) || !stableID.test(target.tailnet_id)) return ''
  const ip = target.server_ip
  const ipv4 = /^100\.(?:6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.\d{1,3}\.\d{1,3}$/.test(ip)
  if (!ipv4 && !/^fd7a:115c:a1e0:[a-f0-9:]+$/.test(ip)) return ''
  let https = ''
  try {
    const host = ipv4 ? ip : '[' + ip + ']'
    if (new URL('http://' + host).hostname !== host) return ''
    if (!ipv4 || target.server_url !== 'http://' + ip + ':8080') {
      const { hostname } = new URL(target.server_url)
      if (!dns.test(hostname) || hostname === 'ts.net' || hostname.endsWith('.ts.net') ||
        hostname.length > 253 || /^\d+$/.test(hostname.split('.').at(-1)!) ||
        target.server_url !== 'https://' + hostname + ':8080') return ''
      https = ' --https ' + hostname
    }
  } catch { return '' }
  const bin = windows
    ? (full ? '.\\observer-agent-full.exe' : '.\\observer-lite.exe')
    : (full ? './observer-agent-full' : './observer-server')
  const dir = windows
    ? (full ? '"$env:LOCALAPPDATA\\TailnetObserver-Full"' : '"$env:LOCALAPPDATA\\TailnetObserver-Collector"')
    : (full ? '"$HOME/.tailnet-observer-full"' : '"$HOME/.tailnet-observer-collector"')
  const mode = full ? 'full' : 'lite'
  const destination = `${ip} ${target.server_node_id} ${target.tailnet_id}${https}`
  const rebind = `${bin} ${mode}-rebind ${dir}`
  if (step === 'stage') return `${rebind} stage ${destination}`
  if (step === 'apply' || step === 'rollback') return `${rebind} ${step}`
  if (step !== 'join') return ''
  const join = `${bin} ${mode}-join ${dir} ${destination}`
  const start = `${bin} ${mode}-run ${dir}`
  return windows ? `${join}; if ($LASTEXITCODE -eq 0) { ${start} }` : `${join} && ${start}`
}
