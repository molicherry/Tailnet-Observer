import { observerVersion } from '../../../ui/observer.ts'

export interface Report {
  updates?: import('./updates').Updates
  background?: import('./background').Background
  at: string
  localName?: string
  setup?: boolean
  tray?: boolean
  controls?: Controls
  connections?: import('./links').Connections
  transport?: import('./paths').Panel
  packet?: import('./packet').Panel
  survey?: import('./survey').SurveyPanel
  environment?: import('./environment').CachedNetwork
  monitor?: { state: string; registration: string; receipt?: string; serverVersion?: string; samples?: import('./links').EchoSample[]; secondSamples?: import('./links').EchoSample[]; paired?: boolean; canPair?: boolean; action?: MonitorAction; revision?: string; configure?: boolean; compare?: boolean; retrying?: boolean; canProbe?: boolean; probing?: boolean; canPassive?: boolean; probeExcluded?: boolean; startup?: string }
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
    online?: number | null; offline?: number | null
    paths?: { direct4: number; direct6: number; peerRelay: number; unknown: number; derp?: number }
  }
}

declare global {
  interface Window {
    runtime?: { EventsOn?(name: string, callback: (value: unknown) => void): () => void }
    go?: { main?: { Desktop?: {
      Inspect(): Promise<Report>
      Control(action: LocalAction | MonitorAction | import('./updates').UpdateAction | import('./background').BackgroundAction | import('./paths').PathAction | import('./packet').CheckAction | 'packet-cancel' | import('./survey').SurveyAction | 'survey-cancel', revision: string): Promise<string>
      Directory?(revision: string, left: number, top: number, width: number, height: number,
        viewportWidth: number, viewportHeight: number): Promise<string>
    } } }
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
  if (!s || !v || (!observerVersion(v.desktop) && v.desktop !== 'v0.0.0-dev') || v.base !== '1.106.6') return unknown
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
  else if (managedLocation(s.location) && windowsTarget(data?.platform) === 'unsupported') result.upgrade = '不在支持范围'
  else if (managedLocation(s.location) && windowsTarget(data?.platform) && result.core !== '未知') {
    if (!same) result.upgrade = '核心版本不一致'
    else if (v.kind === 'observer-dev') result.upgrade = v.desktop === 'v0.0.0-dev' ? '开发版不支持升级' : '使用完整安装包更新'
    else result.upgrade = '需核对构建来源'
  }
  return result
}

function managedLocation(s: string) { return s === 'adjacent' || s === 'companion' }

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
  const presence = n && known(n.online) && known(n.offline) && known(n.expired) &&
    n.online + n.offline + n.expired === counts[0] ? [n.online, n.offline, n.expired] : null
  const p = n?.paths
  const categories = p && [p.direct4, p.direct6, p.peerRelay, p.unknown, ...(p.derp === undefined ? [] : [p.derp])]
  const paths = categories && categories.every(known) &&
    categories.reduce((sum, count) => sum + count, 0) === counts[1] ? categories : null
  const build = platform?.windows_build
  const target = windowsTarget(platform)
  const name = target === 'Server 2022' || target === 'Server 2025' ? 'Windows ' + target : 'Windows'
  const system = known(build) && build > 0 ? name + ' · ' + build : '系统未知'
  const arch = (name?: string) => name === 'amd64' ? 'x64' : name === 'arm64' ? 'ARM64' : '未知'
  const existing = local?.location === 'separate'
  const network = local?.state === 'running' ? label(states, n?.state) : '连接状态未知'
  const placement = existing ? '其他目录的服务' : local?.location === 'adjacent' ? '同目录服务'
    : local?.location === 'companion' ? 'Windows Full 服务目录' : '服务位置未确认'
  const detail = existing ? '当前检测到其他目录中的 Tailscale 服务。'
    : local?.state === 'missing' ? '本机未找到 Tailscale 服务。检查程序不会自动安装。'
    : connected ? '本机服务已连接。采集授权和上报状态需单独核对。'
    : '未获得当前的连接证据。请核对系统服务和本机登录状态。'
  return { ...versionSummary(data), network, connected, detail, counts, presence, paths, existing, signed, placement, system,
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
  shields?: boolean
  exitLAN?: boolean
  usingExit: boolean
  sharing?: number
  advertising: boolean
}

const actionNames = ['login', 'login-key', 'logout', 'connect', 'disconnect', 'dns-on', 'dns-off',
  'routes-on', 'routes-off', 'unattended-on', 'unattended-off', 'exit-choose', 'exit-clear',
  'advertise-on', 'advertise-off', 'shields-on', 'shields-off', 'exit-lan-on', 'exit-lan-off', 'devices',
  'account-switch', 'file-send', 'file-receive', 'drive-list', 'drive-share', 'drive-start', 'drive-stop', 'drive-unshare'] as const

export type LocalAction = typeof actionNames[number]

export function controlView(data?: Report) {
  const c = data?.controls
  const target = windowsTarget(data?.platform)
  if (!c || data?.service.state !== 'running' || !managedLocation(data.service.location) ||
      !target || target === 'unsupported' || !summarize(data).signed ||
      typeof c.revision !== 'string' || !/^[A-Z2-7]{26,64}$/.test(c.revision) ||
      !Array.isArray(c.actions) || !c.actions.length || c.actions.length > actionNames.length ||
      c.actions.some(name => !actionNames.includes(name as LocalAction)) ||
      new Set(c.actions).size !== c.actions.length ||
      [c.dns, c.routes, c.unattended, c.usingExit, c.advertising].some(x => typeof x !== 'boolean')) return
  const has = (action: LocalAction) => c.actions.includes(action)
  if (has('login-key') && (data.network.state !== 'NeedsLogin' || !has('login') || c.actions.length !== 2)) return
  if ((has('shields-on') || has('shields-off')) && typeof c.shields !== 'boolean' ||
      (has('exit-lan-on') || has('exit-lan-off')) && (!c.usingExit || typeof c.exitLAN !== 'boolean') ||
      has('devices') && data.network.state !== 'Running') return
  const files = has('file-send')
  const drive = has('drive-list')
  const accounts = has('account-switch')
  const sharing = c.sharing ?? 0
  if ((accounts && (!has('logout') || !['Stopped', 'Running'].includes(data.network.state))) ||
      (files || drive) && (!accounts || data.network.state !== 'Running') ||
      files !== has('file-receive') || drive !== has('drive-share') || drive !== has('drive-start') || drive !== has('drive-unshare') ||
      !Number.isSafeInteger(sharing) || sharing < 0 || sharing > 512 ||
      has('drive-stop') !== (sharing > 0) || (sharing > 0 && !drive)) return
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
    { label: '阻止传入连接', info: '阻止其他设备通过 Tailnet 访问本机，可能中断远程桌面。', enabled: c.shields === true, action: c.shields ? 'shields-off' : 'shields-on' },
    { label: '出口节点下访问局域网', info: '通过出口节点联网时，仍可直接访问本地网络。', enabled: c.exitLAN === true, action: c.exitLAN ? 'exit-lan-off' : 'exit-lan-on' },
    { label: '无人值守', info: '注销 Windows 后，系统服务仍可保持连接。', enabled: c.unattended, action: c.unattended ? 'unattended-off' : 'unattended-on' },
    { label: '将本机发布为出口', info: '允许其他设备经本机访问互联网，需要网络管理员批准。', enabled: c.advertising, action: c.advertising ? 'advertise-off' : 'advertise-on' },
  ]
  const switches = toggles.filter(t => has(t.action))
  if (switches.length !== c.actions.filter(a => a.endsWith('-on') || a.endsWith('-off')).length ||
      (has('exit-clear') && !c.usingExit) || (has('exit-choose') && c.advertising) ||
      (c.usingExit && switches.some(t => t.action.startsWith('advertise-'))) ||
      (switches.length && data.network.state !== 'Running' && data.network.state !== 'Stopped')) return
  return { revision: c.revision, primary, keyLogin: has('login-key'), switches, accounts, files, drive, sharing, unattended: c.unattended, logout: has('logout'), usingExit: c.usingExit,
    choose: has('exit-choose'), clear: has('exit-clear'), devices: has('devices'), advertising: c.advertising }
}

const monitoring: Record<string, [string, string]> = {
  stopped: ['未开启', '会使用已保存的服务器。首次开启时自动查找，也可以手动选择。'],
  starting: ['正在检查', '正在核对私网配置与当前节点，尚未确认授权。'],
  unconfigured: ['未开启', '开启后会自动查找服务器。也可在同步设置中填写地址。'],
  waiting: ['等待管理员批准', '请管理员在服务器的「采集器」页核对申请编号。申请有效期为 10 分钟，批准后自动同步。'],
  expired: ['申请已过期', '请核实管理员的审批结果，确认过期后再重新申请。'],
  unverified: ['身份未核实', '请核对 Full 服务、网络和服务器私网地址，确保两台设备在同一 Tailnet。'],
  unreachable: ['未连通接收端', '请核对服务器地址、服务端口和 HTTPS 证书。恢复后可再次尝试。'],
  storage: ['配置不可用', '无法安全读取或保存当前用户的配置。请检查本机权限和可用空间。'],
  busy: ['采集器已占用', '请检查是否已有桌面客户端或命令行采集器在运行。'],
  running: ['运行中', '采集器已获得授权。回执可能来自积压批次，不代表最新样本已送达。'],
  buffering: ['离线缓冲', '暂时无法向已配对的私网服务核实授权，已有队列保留在本机。'],
  gap: ['采样有缺口', '本机状态、节点身份或采样连续性未能确认。缺失的时间不会计入路径统计。'],
  delayed: ['正在重试', '部分数据尚未收到回执，待传记录保留在本机。'],
  paused: ['已暂停', '请核对服务器授权和本机连接，处理后再开启同步。'],
  detached: ['连接状态已变化', '无法确认原来的身份。可以先暂停同步并检查 VPN 连接。'],
  stopping: ['正在暂停', '正在等待上一轮同步结束。'],
  failed: ['采集未运行', '请检查 Full 配置、权限和网络，以及是否已有其他采集进程占用此配置。'],
}
const registrations: Record<string, string> = {
  unknown: '未核验', pending: '等待批准', approved: '已确认', rejected: '已拒绝',
}
export type MonitorAction = 'monitor-start' | 'monitor-stop' | 'monitor-configure' | 'monitor-compare' | 'monitor-probe' | 'monitor-pair' | 'monitor-passive' | 'monitor-startup-on' | 'monitor-startup-off'

export function monitorView(data?: Report) {
  if (!data) return
  const m = data.monitor
  if (!m || !Object.hasOwn(monitoring, m.state)) return
  const starting = m.action === 'monitor-start'
  const stopping = m.action === 'monitor-stop'
  const valid = typeof m.revision === 'string' && /^[A-Z2-7]{26,64}$/.test(m.revision)
  if (starting && (!valid || data.network.state !== 'Running' ||
      controlView(data)?.revision !== m.revision ||
      !['stopped', 'failed', 'unconfigured', 'paused', 'expired', 'busy', 'storage', 'unverified', 'unreachable'].includes(m.state))) return
  if (stopping && (!valid || ['stopped', 'failed', 'stopping'].includes(m.state))) return
  if (!starting && !stopping && m.state !== 'stopping') return
  let [status, info] = monitoring[m.state]!
  const detached = m.state === 'detached' || m.state === 'stopping'
  const approval = m.registration === 'approved' &&
    ['running', 'delayed', 'gap', 'paused'].includes(m.state) && !starting
  const pending = m.state === 'waiting' && m.registration === 'pending'
  const denied = m.state === 'paused' && m.registration === 'rejected'
  if (pending && m.retrying === true) {
    status = '正在重查审批'
    info = '申请已送达，暂时无法读取审批结果。将在原有效期内自动重试，确认批准前不会采集。'
  }
  if (denied) info = '申请被拒绝、已过期或授权已撤销。请与管理员核对后重新申请。'
  if ((m.state === 'running' && !approval) || (m.state === 'waiting' && !pending)) {
    status = '状态未核验'
    info = '当前采集和授权状态不一致，请刷新复核。'
  }
  const registration = !detached && (approval || pending || denied) ? registrations[m.registration]! : registrations.unknown!
  const receipt = !starting && !detached && (approval || denied) && typeof m.receipt === 'string' &&
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z$/.test(m.receipt) && Date.parse(m.receipt) <= Date.parse(data.at)
    ? new Date(m.receipt).toLocaleString('zh-CN', { hour12: false }) : ''
  const ready = approval && stopping && !detached && m.state !== 'paused' && controlView(data)?.revision === m.revision
  const confirmed = ready && receipt && data.network.state === 'Running'
  const serverVersion = confirmed ? observerVersion(m.serverVersion) : ''
  const server = serverVersion
    ? serverVersion + (Date.parse(data.at) - Date.parse(m.receipt!) > 90_000 || m.state !== 'running' ? ' · 上次回执' : '')
    : confirmed ? '回执未提供' : '未确认'
  const startup = ((starting && m.registration === 'unknown' && m.state !== 'expired') || ready) &&
    data.network.state === 'Running' && controlView(data)?.revision === m.revision &&
    (m.startup === 'ask' || m.startup === 'on' || m.startup === 'off' || m.startup === 'checking' || m.startup === 'unavailable' ||
      (m.startup === 'setup' && starting && m.configure === true && m.state === 'stopped'))
    ? m.startup : undefined
  if (startup === 'setup') info = '开启后会自动查找服务器。也可在同步设置中填写地址。'
  const recent = !!confirmed && m.state === 'running' && Date.parse(data.at) - Date.parse(m.receipt!) <= 90_000
  return { status, info, registration, receipt, server, state: m.state, recent, approved: ready && m.state === 'running', waiting: pending && !detached, action: m.action, revision: m.revision,
    renew: denied || m.state === 'expired',
    startup,
    probing: ready && m.probing === true,
    excluded: ready && m.probeExcluded === true && !m.probing,
    canProbe: ready && m.canProbe === true && !m.probing && !m.canPassive,
    canPair: ready && m.probing === true && m.canPassive === true && m.canPair === true && !m.paired && !m.canProbe,
    paired: ready && m.probing === true && m.canPassive === true && m.paired === true && !m.canPair && !m.canProbe,
    canPassive: ready && m.probing === true && m.canPassive === true && !m.canProbe,
    configure: starting && m.configure === true,
    compare: pending && stopping && m.compare === true && controlView(data)?.revision === m.revision,
    label: starting ? '开启同步' : stopping ? '暂停同步' : '', active: stopping }
}

const responses: Record<string, string> = {
  'update-requested': '已提交请求。请在“客户端更新”中核对结果。',
  'background-opened': '请在 Windows 窗口确认。同步状态会自动刷新。',
  'background-busy': '正在核对本机的同步设置，请稍后查看「监控同步」。',
  'sync-details': '请在 Windows 窗口查看服务器信息。',
  'sync-paused': '同步已暂停，未能确认开机设置。请检查当前状态，需要时重新开启同步。',
  'survey-complete': '本次中继测量已完成，可在本机查看结果。',
  'survey-partial': '部分站点未能完成验证，请查看各站结果。',
  'survey-expired': '测量时间已到。已预留的额度不会返还。',
  'survey-unavailable': '未能核实测量条件。请确认双方在线、本站运行私有中继并且 Full 已更新。监控接收端不能作为目标。',
  'survey-disabled': '本机已禁用主动测量，或本次授权已撤回。',
  'survey-budget': '站点正在冷却，或本机的并发、小时额度不足。请稍后再试。',
  'packet-complete': '体检已完成，请查看本机测量结果。',
  'packet-expired': '检查时间已到，未得到完整结果。已预留的额度不会返还。',
  'packet-unavailable': '未能核实体检条件。请核对当前采集配置、对端身份和 Full 版本。监控接收端不能作为测试目标。',
  'packet-disabled': '本机已禁用主动测量，或本次授权已撤回。',
  'packet-budget': '测量正在冷却，或并发、小时额度不足。请稍后再试。',
  'probe-picker': '无法打开测量设备列表。请回到客户端前台并重试，原采集保持不变。',
  'probe-skipped': '未选择设备，继续被动采集。',
  'probe-review': '未能确认测量目标，仍在被动采集。请在本机重新选择。',
  'pair-skipped': '未添加对端，保留原有测量。',
  'pair-review': '未能确认第二台设备，保留原有测量。',
  'tool-window': '无法打开或核实本机窗口。请回到桌面客户端重试。',
  'profile-busy': '采集或共享尚未安全停止，未切换账号。',
  'profile-halted': '已停止本窗口的采集和共享。账号状态发生变化，未继续切换。',
  'profile-unavailable': '无法核对当前用户的账号列表，请确认服务与登录状态。',
  'profile-empty': '当前 Windows 用户没有其他可切换的已登录账号。',
  'profile-changed': '已切换账号。请核对连接，再为当前账号开启同步。',
  'profile-unknown': '未能确认切换结果。请核对当前账号和连接，暂勿重复切换。',
  'drive-empty': '本机还没有共享目录。可选择“新建共享”。',
  'drive-denied': '未能读取 Taildrive 配置，请核对当前账号和网络的共享权限。',
  'drive-already': '这个目录已在当前窗口提供共享。',
  'drive-exists': '共享名称或目录已存在，请核对共享列表。',
  'drive-path': '该目录或名称不可用。请选择普通本地数据目录，避开系统目录和重解析点。',
  'drive-enabled': '本机已启动目录共享。其他设备能否访问取决于网络策略和权限。',
  'drive-configured': '未能确认共享已启动。请先查看已有共享，再按需启动。',
  'drive-unknown': '未能确认共享状态，请先核对共享列表与当前窗口。',
  'drive-stopped': '已停止本窗口提供的目录访问，共享配置仍保留。',
  'drive-viewed': '已关闭共享详情。',
  'drive-removed': '已移除共享配置，本地文件保留。',
  'drop-denied': '无法获取 Taildrop 设备，请核对当前账号、文件传输权限和在线状态。',
  'drop-empty': '暂时没有同账号下可接收文件的在线设备。',
  'drop-inbox': '无法安全读取待收文件，请检查 Taildrop 权限和文件名。',
  'drop-saved': '已保存文件并确认待收项已移除。',
  'drop-sent': 'Taildrop 已确认传输完成。请在对端查看待收文件。',
  'drop-unknown': '没有收到完整传输回执，请先在接收设备核对。',
  'file-exists': '目标已有同名文件，未覆盖。请选择其他保存目录。',
  'inbox-empty': '暂时没有待收文件。',
  'receipt-unknown': '文件已保存，但未确认待收项移除。请先核对本地文件。',
  'transfer-cancelled': '已请求取消传输，请在两端核对结果。',
  'partial-file': '保存未完成，临时文件清理失败。请检查本次保存目录，待收文件仍保留。',
  'receive-failed': '未能完成保存，请检查磁盘空间和写入权限后重试。',
  'unsafe-path': '无法安全打开文件或目录。请选择普通本地文件或目录。',
  'stopped-check': '同步已暂停。连接有变化，请核实后再开启同步。',
  compared: '请以接收端的实际审批结果为准。',
  'startup-starting': '已开启自动同步，正在核对当前授权。',
  'startup-on': '下次打开客户端时会自动同步。',
  'startup-off': '已关闭自动同步。当前任务保持不变。',
  'startup-next': '已保存选择。本次未启动，请核对连接后手动启动。',
  'startup-unconfirmed': '未能确认启动设置，请刷新后核对。当前任务保持不变。',
  monitoring: '正在检查同步状态。请查看下方进度。',
  'receiver-check': '暂时没找到可核实的服务器，未提交申请。请确认 VPN 已连接，或打开「同步设置」手动填写地址。',
  stopping: '正在暂停同步。VPN 保持连接。',
  browser: '已请求打开 Tailscale 官方页面。请在浏览器中授权，然后刷新状态。',
  'key-invalid': '请填写完整的设备入网密钥。',
  'key-submitted': '已提交入网请求。请核对最新状态，部分网络还需要管理员批准。',
  'path-set': '已保存本次选路设置。请看当前路径和对端验证状态。',
  'path-saved': '已在本机保存预设。下次填入后，请核对中继并点击应用设置。',
  'path-cleared': '已清除本机当前账号和网络的预设。正在使用的连接保持不变。',
  'path-store-error': '未能保存预设。请检查本机用户权限。最多保留 8 条预设。',
  'path-native': '已恢复默认选路。是否直连取决于当前网络。',
  requested: '本机服务已接收请求。实际连接状态以上方最近一次检查为准。',
  cancelled: '操作已取消。', refresh: '状态已变化或操作已过期，请核对刷新后的状态。',
  unavailable: '本次操作不可用，请检查本机服务和当前账号权限。',
  unconfirmed: '未能确认操作结果。请先核对本机状态，避免重复操作。',
}

export function responseText(code: unknown) {
  return typeof code === 'string' && Object.hasOwn(responses, code) ? responses[code]! : responses.unconfirmed!
}
