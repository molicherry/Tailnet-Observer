export const serviceLabels = {
  'background-enable': '开启同步',
  'background-compare': '查看申请编号',
  'background-resume': '恢复同步',
  'background-pause': '暂停同步',
  'background-remove': '移除开机同步设置',
  'background-server': '查看服务器',
  'background-switch': '改为退出后继续同步',
} as const

export type BackgroundAction = keyof typeof serviceLabels
export interface Background {
  revision: string; state: string; automatic: boolean; actions: BackgroundAction[]
  lastAck?: number; retrySeconds?: number; requires?: string
}

const needs: Record<string, [string, string]> = {
  offline: ['等待连接', '请先连接 VPN。只向核对过的服务器同步。'],
  unknown: ['等待核对', '暂时无法核实本机 Full 的读取能力。请稍后刷新。'],
  foreground: ['请核对同步状态', '正在读取客户端的同步状态，暂时不能申请开机同步。'],
  core: ['需更新核心', '可先在客户端中同步。如需退出后继续，请更新完整安装包。'],
  unattended: ['需开启无人值守', '可先在客户端中同步。如需退出后继续，请在「VPN 设置」开启无人值守。'],
}

const states: Record<string, [string, string]> = {
  absent: ['未开启', '会自动查找服务器。确认后向管理员申请同步，获批前不采集。'],
  starting: ['正在启动', '正在检查连接。出现申请编号后才需要管理员批准。'],
  'checking-core': ['核验本机核心', '正在核对 Full 服务和进程身份。若反复重试，请检查完整安装包和本机服务状态。'],
  'checking-feed': ['读取本机状态', '后台服务正在通过专用通道读取 Full。若反复重试，请检查 VPN 连接和无人值守设置。'],
  'checking-receiver': ['核验接收端', '本机状态已读取。正在核对原接收端的连接和身份，请确认它仍在同一网络中。'],
  'waiting-vpn': ['等待连接', '请检查本机 VPN 和服务器。连接恢复后会自动重试。'],
  pending: ['等待管理员批准', '请管理员在服务器的「采集器」页核对申请编号。批准后自动同步，无需再次开启。'],
  approved: ['已批准', '正在等待服务器确认收到数据。'],
  reporting: ['同步中', '服务器已收到数据，可能包含之前暂存的记录。'],
  buffering: ['正在暂存', '上报延迟或采样有缺口。请核对连接，恢复后将自动补传可用数据。'],
  retrying: ['正在重试', '暂时无法完成注册或上报。恢复后会自动继续。'],
  rejected: ['授权不可用', '申请被拒绝、已过期或授权已撤销。确认后可在同步设置中移除旧设置，再重新申请。'],
  invalid: ['需要检查', '暂时无法核实本机身份或原服务器，已停止同步。请先核对连接和原有授权。'],
  stopping: ['正在暂停', '正在暂停同步。VPN 会保持连接。'],
  stopped: ['已暂停', '可恢复原来的同步设置。恢复后只向原服务器发送。'],
  stale: ['心跳超时', '无法确认当前同步状态。请检查服务器上次收到数据的时间。'],
  unavailable: ['无法核实', '无法读取已安装的后台服务。请先在本机核对服务及安装状态。'],
}

export function backgroundView(v?: Background, at?: string) {
  if (!v || !Object.hasOwn(states, v.state) || typeof v.automatic !== 'boolean' ||
      typeof v.revision !== 'string' || !/^[A-Z2-7]{26,64}$/.test(v.revision) || !Array.isArray(v.actions)) return
  const required = v.state === 'absent' && v.requires !== undefined
  const [label, hint] = required
    ? needs[typeof v.requires === 'string' && Object.hasOwn(needs, v.requires) ? v.requires : 'unknown']!
    : states[v.state]!
  const actions = [...new Set(v.actions)].filter(action => {
    if (typeof action !== 'string' || !Object.hasOwn(serviceLabels, action)) return false
    if (v.state === 'absent') return !v.automatic && (action === 'background-enable' && !required ||
      action === 'background-switch' && v.requires === 'foreground')
    if (v.state === 'unavailable' || v.state === 'stopping') return false
    if (action === 'background-server') return true
    if (action === 'background-compare') return v.state === 'pending'
    if (action === 'background-resume') return v.state === 'stopped'
    if (action === 'background-pause') return !['invalid', 'rejected'].includes(v.state) && (v.automatic || v.state !== 'stopped')
    return action === 'background-remove'
  })
  const last = (v.lastAck ?? 0) * 1000
  const elapsed = Date.parse(at ?? '') - last
  const checking = ['checking-core', 'checking-feed', 'checking-receiver'].includes(v.state)
  const canRetry = checking || v.state === 'waiting-vpn' || v.state === 'retrying'
  const hasAck = typeof v.lastAck === 'number' && Number.isSafeInteger(v.lastAck) && last > 0 && elapsed >= 0 &&
    (canRetry || ['reporting', 'buffering', 'approved'].includes(v.state))
  const reporting = v.state === 'reporting' && hasAck && elapsed <= 90_000
  const retry = v.retrySeconds
  const delay = canRetry && retry && Number.isInteger(retry) && retry > 0 && retry <= 120 ? retry : 0
  return {
    revision: v.revision, actions, reporting, state: v.state,
    requirement: required && typeof v.requires === 'string' && Object.hasOwn(needs, v.requires) ? v.requires : '',
    status: v.state === 'reporting' && !reporting ? '回执待复核' : label,
    info: v.state === 'reporting' && !reporting ? '暂时无法确认最近的上报，请核对接收端。' :
      checking && delay ? '此步骤尚未通过，当前无需审批。' + hint : hint,
    receipt: hasAck ? new Date(last).toLocaleString('zh-CN', { hour12: false }) : '',
    installed: v.state !== 'absent', unavailable: v.state === 'unavailable',
    automatic: v.automatic, pending: v.state === 'pending', delay,
  }
}
