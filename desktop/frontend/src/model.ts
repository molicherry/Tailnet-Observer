export interface Report {
  at: string
  controls?: Controls
  monitor?: { state: string; registration: string; receipt?: string; action?: MonitorAction; revision?: string }
  platform: {
    windows_build: number
    native_arch: string
    binary_arch: string
    windows_10_11_x64_target: boolean
    windows_server_x64_target?: boolean
    wintun_0_14_1_sha256: string
    wintun_signature: string
  }
  service: { state: string; location: string; startup?: string }
  versions?: { desktop: string; base: string; core: string; kind: string }
  network: {
    state: string; peers: number | null; active: number | null; expired: number | null
    paths?: { direct4: number; direct6: number; peerRelay: number; unknown: number }
  }
}

declare global {
  interface Window {
    go?: { main?: { Desktop?: { Inspect(): Promise<Report>; Control(action: LocalAction | MonitorAction, revision: string): Promise<string> } } }
  }
}

const states: Record<string, string> = {
  Running: '已连接', Stopped: '已停止', Starting: '正在连接',
  NeedsLogin: '等待登录', NeedsMachineAuth: '等待设备批准', expired: '本机密钥已过期',
  NoState: '尚未初始化',
}
const services: Record<string, string> = {
  running: '运行中', stopped: '已停止', missing: '未安装', paused: '已暂停', changing: '状态切换中',
}
const startups: Record<string, string> = {
  automatic: '自动', delayed: '自动（延迟启动）', manual: '手动', disabled: '已禁用',
}
const signatures: Record<string, string> = {
  verified_cached: '缓存验证通过', revocation_unknown: '无法确认吊销状态', untrusted: '未通过验证',
  verification_error: '验证出错', not_checked: '未核验',
}
const hashes: Record<string, string> = {
  match: '摘要一致', mismatch: '摘要不一致', missing: '本目录未提供',
  unreadable: '无法读取', unsupported_arch: '架构不支持',
}
function label(dict: Record<string, string>, key?: string) {
  return key && Object.hasOwn(dict, key) ? dict[key]! : '未知'
}

// Older workstation reports have no Server flag. Never infer a Server
// edition from a build number shared with desktop Windows.
function windowsTarget(p?: Report['platform']) {
  if (!p || typeof p.windows_10_11_x64_target !== 'boolean') return
  if (p.native_arch !== 'amd64' || p.binary_arch !== 'amd64') return 'unsupported'
  if (p.windows_10_11_x64_target) {
    return p.windows_server_x64_target === false || p.windows_server_x64_target === undefined ? 'workstation' : 'unsupported'
  }
  if (p.windows_server_x64_target === true) {
    if (p.windows_build === 20348) return 'Server 2022'
    if (p.windows_build === 26100) return 'Server 2025'
  }
  return 'unsupported'
}

function versionSummary(data?: Report) {
  const s = data?.service
  const v = data?.versions
  const startup = s?.state === 'missing' ? '不适用' : label(startups, s?.startup)
  const unknown = { startup, desktop: '未知', core: '未知', upgrade: '未核验' }
  // This UI is bundled with one development kit. Do not accept a service
  // response as a claim that a release is signed, installed or up to date.
  if (!s || v?.desktop !== 'v0.0.0-dev' || v.base !== '1.106.4') return unknown
  const result = { ...unknown, desktop: v.desktop }
  const number = typeof v.core === 'string' && /^1\.(?:0|[1-9][0-9]{0,2})\.(?:0|[1-9][0-9]{0,2})$/.test(v.core)
  const same = number && v.core === v.base
  if (s.state === 'running' && number) {
    if (same && v.kind === 'observer-dev') result.core = v.core + ' · Full 开发版'
    else if (same && v.kind === 'unstamped') result.core = v.core + ' · 标识不完整'
    else if (v.kind === 'reported') result.core = v.core
  }
  if (s.state === 'missing') result.upgrade = '未安装本机服务'
  else if (s.location === 'separate') result.upgrade = '需单独迁移'
  else if (s.location === 'adjacent' && windowsTarget(data?.platform) === 'unsupported') result.upgrade = '不在支持范围'
  else if (s.location === 'adjacent' && windowsTarget(data?.platform) && result.core !== '未知') {
    if (!same) result.upgrade = '核心版本不一致'
    else if (v.kind === 'observer-dev') result.upgrade = '开发版不支持升级'
    else result.upgrade = '需核对构建来源'
  }
  return result
}

export function summarize(data?: Report) {
  const n = data?.network
  const platform = data?.platform
  const local = data?.service
  const digest = platform?.wintun_0_14_1_sha256
  const signed = digest === 'match' && platform?.wintun_signature === 'verified_cached'
  const connected = n?.state === 'Running' && local?.state === 'running'
  const known = (count?: number | null): count is number => count != null && Number.isSafeInteger(count) && count >= 0
  const counts = n && connected && known(n.peers) && known(n.expired) && known(n.active) &&
    n.expired + n.active <= n.peers ? [n.peers, n.active, n.expired] : [null, null, null]
  const p = n?.paths
  const categories = p && [p.direct4, p.direct6, p.peerRelay, p.unknown]
  const paths = categories && categories.every(known) &&
    categories.reduce((sum, count) => sum + count, 0) === counts[1] ? categories : null
  const build = platform?.windows_build
  const target = windowsTarget(platform)
  const name = target === 'Server 2022' || target === 'Server 2025' ? 'Windows ' + target : 'Windows'
  const system = known(build) && build > 0 ? name + ' · ' + build : '系统未知'
  const arch = (name?: string) => name === 'amd64' ? 'x64' : name === 'arm64' ? 'ARM64' : '未知'
  const existing = local?.location === 'separate'
  const network = local?.state === 'running' ? label(states, n?.state) : '连接状态未知'
  const placement = existing ? '其他目录的服务' : local?.location === 'adjacent' ? '同目录服务' : '服务位置未确认'
  const detail = existing ? '当前检测到其他目录中的 Tailscale 服务。'
    : local?.state === 'missing' ? '本机未找到 Tailscale 服务。检查程序不会自动安装。'
    : connected ? '本机服务已连接。采集授权和上报状态需单独核对。'
    : '未获得当前的连接证据。请核对系统服务和本机登录状态。'
  return { ...versionSummary(data), network, connected, detail, counts, paths, existing, signed, placement, system,
    native: arch(platform?.native_arch), process: arch(platform?.binary_arch),
    service: label(services, local?.state), digest: label(hashes, digest),
    signature: label(signatures, platform?.wintun_signature),
  }
}

export interface Controls {
  revision: string
  actions: string[]
  dns: boolean
  routes: boolean
  unattended: boolean
  usingExit: boolean
  advertising: boolean
}

const actionNames = ['login', 'logout', 'connect', 'disconnect', 'dns-on', 'dns-off',
  'routes-on', 'routes-off', 'unattended-on', 'unattended-off', 'exit-choose', 'exit-clear',
  'advertise-on', 'advertise-off'] as const

export type LocalAction = typeof actionNames[number]

export function controlView(data?: Report) {
  const c = data?.controls
  const target = windowsTarget(data?.platform)
  if (!c || data?.service.state !== 'running' || data.service.location !== 'adjacent' ||
      !target || target === 'unsupported' || !summarize(data).signed ||
      typeof c.revision !== 'string' || !/^[A-Z2-7]{26,64}$/.test(c.revision) ||
      !Array.isArray(c.actions) || !c.actions.length || c.actions.length > actionNames.length ||
      c.actions.some(name => !actionNames.includes(name as LocalAction)) ||
      new Set(c.actions).size !== c.actions.length ||
      [c.dns, c.routes, c.unattended, c.usingExit, c.advertising].some(x => typeof x !== 'boolean')) return
  const has = (action: LocalAction) => c.actions.includes(action)
  const main = [
    { action: 'login', label: '登录 Tailscale', states: ['NoState', 'NeedsLogin', 'expired'] },
    { action: 'connect', label: '连接', states: ['Stopped'] },
    { action: 'disconnect', label: '断开连接', states: ['Running', 'Starting', 'NeedsMachineAuth'] },
  ] as const
  const primary = main.find(item => has(item.action))
  if (!primary || !(primary.states as readonly string[]).includes(data.network.state) ||
      main.filter(item => has(item.action)).length !== 1) return
  const toggles: { label: string; info: string; enabled: boolean; action: LocalAction }[] = [
    { label: '使用 Tailnet DNS', info: '接受网络下发的 DNS 配置，包括已启用的 MagicDNS。', enabled: c.dns, action: c.dns ? 'dns-off' : 'dns-on' },
    { label: '接受子网路由', info: '通过其他设备访问它们发布的子网。', enabled: c.routes, action: c.routes ? 'routes-off' : 'routes-on' },
    { label: '无人值守', info: '注销 Windows 后，系统服务仍可保持连接。', enabled: c.unattended, action: c.unattended ? 'unattended-off' : 'unattended-on' },
    { label: '将本机发布为出口', info: '允许其他设备经本机访问互联网，需要网络管理员批准。', enabled: c.advertising, action: c.advertising ? 'advertise-off' : 'advertise-on' },
  ]
  const switches = toggles.filter(t => has(t.action))
  if (switches.length !== c.actions.filter(a => a.endsWith('-on') || a.endsWith('-off')).length ||
      (has('exit-clear') && !c.usingExit) || (has('exit-choose') && c.advertising) ||
      (c.usingExit && switches.some(t => t.action.startsWith('advertise-'))) ||
      (switches.length && data.network.state !== 'Running' && data.network.state !== 'Stopped')) return
  return { revision: c.revision, primary, switches, logout: has('logout'), usingExit: c.usingExit,
    choose: has('exit-choose'), clear: has('exit-clear'), advertising: c.advertising }
}

const monitoring: Record<string, [string, string]> = {
  stopped: ['未启动', '仅使用当前用户已配对的 Full 配置。私网批准后，每 30 秒采集一次。'],
  starting: ['正在检查', '正在核对私网配置与当前节点，尚未确认授权。'],
  unconfigured: ['需检查配对', '未找到可用的当前用户 Full 配置。请核对默认目录和访问权限。'],
  waiting: ['等待批准', '请在已配对的私网看板确认本机的采集申请。'],
  running: ['运行中', '采集器已获得授权。回执可能来自积压批次，不代表最新样本已送达。'],
  buffering: ['离线缓冲', '暂时无法向已配对的私网服务核实授权，已有队列保留在本机。'],
  gap: ['采样有缺口', '本机状态、节点身份或采样连续性未能确认。缺失的时间不会计入路径统计。'],
  delayed: ['正在重试', '部分数据尚未收到回执，待传记录保留在本机。'],
  paused: ['上报已暂停', '请核对私网授权、绑定和本机状态。处理后再启动采集。'],
  detached: ['连接状态已变化', '无法复核启动时的身份。仍可停止本窗口启动的采集。'],
  stopping: ['正在停止', '正在等待本窗口的采集进程退出。'],
  failed: ['采集未运行', '请检查 Full 配置、权限和网络，以及是否已有其他采集进程占用此配置。'],
}
const registrations: Record<string, string> = {
  unknown: '未核验', pending: '等待批准', approved: '已确认', rejected: '已拒绝',
}
export type MonitorAction = 'monitor-start' | 'monitor-stop'

export function monitorView(data?: Report) {
  if (!data) return
  const m = data.monitor
  if (!m || !Object.hasOwn(monitoring, m.state)) return
  const starting = m.action === 'monitor-start'
  const stopping = m.action === 'monitor-stop'
  const valid = typeof m.revision === 'string' && /^[A-Z2-7]{26,64}$/.test(m.revision)
  if (starting && (!valid || data.network.state !== 'Running' ||
      controlView(data)?.revision !== m.revision || !['stopped', 'failed', 'unconfigured', 'paused'].includes(m.state))) return
  if (stopping && (!valid || ['stopped', 'failed', 'stopping'].includes(m.state))) return
  if (!starting && !stopping && m.state !== 'stopping') return
  let [status, info] = monitoring[m.state]!
  const detached = m.state === 'detached' || m.state === 'stopping'
  const approval = m.registration === 'approved' &&
    ['running', 'delayed', 'gap', 'paused'].includes(m.state) && !starting
  const pending = m.state === 'waiting' && m.registration === 'pending'
  const denied = m.state === 'paused' && m.registration === 'rejected'
  if ((m.state === 'running' && !approval) || (m.state === 'waiting' && !pending)) {
    status = '状态未核验'
    info = '当前采集和授权状态不一致，请刷新复核。'
  }
  const registration = !detached && (approval || pending || denied) ? registrations[m.registration]! : registrations.unknown!
  const receipt = !starting && !detached && (approval || denied) && typeof m.receipt === 'string' &&
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z$/.test(m.receipt) && Date.parse(m.receipt) <= Date.parse(data.at)
    ? new Date(m.receipt).toLocaleString('zh-CN', { hour12: false }) : ''
  return { status, info, registration, receipt, action: m.action, revision: m.revision,
    label: starting ? '启动采集' : stopping ? '停止采集' : '', active: stopping }
}

const responses: Record<string, string> = {
  monitoring: '已发起监控检查，请查看下方私网授权和收发情况。',
  stopping: '已请求停止本次采集。系统 VPN 不受此操作影响。',
  browser: '已请求打开 Tailscale 官方页面。请在浏览器中授权，然后刷新状态。',
  requested: '本机服务已接收请求。实际连接状态以上方最近一次检查为准。',
  cancelled: '操作已取消。', refresh: '状态已变化或操作已过期，请核对刷新后的状态。',
  unavailable: '本次操作不可用，请检查本机服务和当前账号权限。',
  unconfirmed: '未能确认操作结果。请先核对本机状态，避免重复操作。',
}

export function responseText(code: unknown) {
  return typeof code === 'string' && Object.hasOwn(responses, code) ? responses[code]! : responses.unconfirmed!
}
