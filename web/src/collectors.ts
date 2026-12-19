import type { JoinTarget } from './model'

const stableID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/
const dns = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/

// Only produce a command for canonical private endpoints. User-controlled
// labels and telemetry never enter either shell's argument list.
export function joinCommand(target: JoinTarget | undefined, windows: boolean) {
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
  const bin = windows ? '.\\observer-lite.exe' : './observer-server'
  const dir = windows ? '"$env:LOCALAPPDATA\\TailnetObserver-Collector"' : '"$HOME/.tailnet-observer-collector"'
  const join = `${bin} lite-join ${dir} ${ip} ${target.server_node_id} ${target.tailnet_id}${https}`
  const start = `${bin} lite-run ${dir}`
  return windows ? `${join}; if ($LASTEXITCODE -eq 0) { ${start} }` : `${join} && ${start}`
}
