export const serviceLabels = {
  'background-enable': '开启开机采集',
  'background-compare': '核对申请',
  'background-resume': '恢复后台采集',
  'background-pause': '停用后台采集',
  'background-remove': '移除服务',
} as const

export type BackgroundAction = keyof typeof serviceLabels
export interface Background {
  revision: string; state: string; automatic: boolean; actions: BackgroundAction[]
  lastAck?: number; retrySeconds?: number; requires?: string
}

const needs: Record<string, [string, string]> = {
  offline: ['等待连接', '请先连接本机 Full。后台采集只会向核对过的接收端上报。'],
  unknown: ['等待核对', '暂时无法核实本机 Full 的读取能力。请稍后刷新。'],
  foreground: ['桌面正在采集', '如要改用后台服务，请先停止本窗口采集。已有的桌面授权不会被自动撤销。'],
  core: ['需更新核心', '当前网络核心不支持后台采集。请使用配套的完整安装包更新核心，期间可继续使用桌面采集。'],
  unattended: ['需开启无人值守', '后台采集要求退出桌面后仍能连接 VPN。请按需开启无人值守，或继续使用桌面采集。'],
}

const states: Record<string, [string, string]> = {
  absent: ['未启用', '无需登录 Windows，关掉桌面客户端后仍可上报。使用单独的授权，只做被动采集。'],
  starting: ['正在启动', '后台采集正在准备。出现“核对申请”后才需要到接收端审批。'],
  'checking-core': ['核验本机核心', '正在核对 Full 服务和进程身份。若反复重试，请检查完整安装包和本机服务状态。'],
  'checking-feed': ['读取本机状态', '后台服务正在通过专用通道读取 Full。若反复重试，请检查 VPN 连接和无人值守设置。'],
  'checking-receiver': ['核验接收端', '本机状态已读取。正在核对原接收端的连接和身份，请确认它仍在同一网络中。'],
  'waiting-vpn': ['等待连接', '请检查本机 VPN 和接收端。连接恢复后会自动重试。'],
  pending: ['等待批准', '核对本机申请编号，再到接收端的采集器页面批准。若已有同节点的 Full 授权，请先核实旧授权的用途。'],
  approved: ['已批准', '正在等待接收端确认上报。'],
  reporting: ['已收到回执', '回执可能对应暂存的批次。请在接收端核对最新样本。'],
  buffering: ['正在暂存', '上报延迟或采样有缺口。请核对连接，恢复后将自动补传可用数据。'],
  retrying: ['正在重试', '暂时无法完成注册或上报。恢复后会自动继续。'],
  rejected: ['授权不可用', '申请未获批准、已过期或授权被撤销。服务已停止，请核实后移除并重新申请。'],
  invalid: ['需要检查', '本机配置、网络身份或接收端绑定无法核实，采集已停止。请核实原有授权后再操作。'],
  stopping: ['正在停止', '正在关闭后台采集，不会停止系统 VPN。'],
  stopped: ['已停止', '已保留后台授权和待发数据。恢复后只向原接收端发送。'],
  stale: ['心跳超时', '无法确认当前采集状态。请检查服务和接收端最近的回执。'],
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
    if (v.state === 'absent') return action === 'background-enable' && !v.automatic && !required
    if (v.state === 'unavailable' || v.state === 'stopping') return false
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
    revision: v.revision, actions, reporting,
    status: v.state === 'reporting' && !reporting ? '回执待复核' : label,
    info: v.state === 'reporting' && !reporting ? '暂时无法确认最近的上报，请核对接收端。' :
      checking && delay ? '此步骤尚未通过，当前无需审批。' + hint : hint,
    receipt: hasAck ? new Date(last).toLocaleString('zh-CN', { hour12: false }) : '',
    installed: v.state !== 'absent', unavailable: v.state === 'unavailable',
    automatic: v.automatic, pending: v.state === 'pending', delay,
  }
}
