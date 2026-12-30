import type { backgroundView, BackgroundAction } from './background'
import type { monitorView, MonitorAction } from './model'

type Service = NonNullable<ReturnType<typeof backgroundView>>
type Client = NonNullable<ReturnType<typeof monitorView>>
export type SyncAction = BackgroundAction | MonitorAction
export type SyncChoice = { action: SyncAction; label: string; checked?: boolean }
type SyncView = {
  status: string
  info: string
  behavior: string
  receipt: string
  server: string
  recent: boolean
  waiting: boolean
  firstUse: boolean
  primary?: SyncChoice
  options: SyncChoice[]
  startup?: Client['startup']
  delay?: number
}

const compare = (action: SyncAction): SyncChoice => ({ action, label: '查看申请编号' })
const start = (action: SyncAction, label = '开启同步'): SyncChoice => ({ action, label, checked: false })
const pause = (action: SyncAction): SyncChoice => ({ action, label: '暂停同步', checked: true })

// This is a projection of one native observation, never an instruction to
// start, stop or grant anything. Do not combine capabilities across reads.
export function syncView(m?: Client, b?: Service): SyncView | undefined {
  if (!m && !b) return
  const unknown: SyncView = {
    status: '等待核对', info: '请刷新后确认当前同步状态。使用 VPN 不受影响。', behavior: '',
    receipt: '', server: '', recent: false, waiting: false, firstUse: false, options: [],
  }
  if (b && m?.revision && b.revision !== m.revision) return unknown
  const options: SyncChoice[] = []
  const foreground = !!m && (m.active || m.state === 'stopping')
  const idleService = b?.state === 'stopped' && !b.automatic
  if (b && b.installed && (!foreground || !idleService)) {
    // An unexpected overlap is never evidence that both are authorized.
    if (foreground) {
      return { ...unknown, status: '请核对同步状态', info: '检测到两项同步任务。请先暂停客户端中的任务，再核对这台电脑的同步状态。',
        primary: m?.action === 'monitor-stop' ? { action: 'monitor-stop', label: '暂停客户端任务' } : undefined }
    }
    const has = (a: BackgroundAction) => b.actions.includes(a)
    let primary: SyncChoice | undefined
    if (b.pending && has('background-compare')) primary = compare('background-compare')
    else if (has('background-resume')) primary = start('background-resume', '恢复同步')
    else if (has('background-pause') && !b.pending) primary = pause('background-pause')
    if (has('background-server') && !b.pending) options.push({ action: 'background-server', label: '查看服务器' })
    if (has('background-pause') && primary?.action !== 'background-pause') options.push(pause('background-pause'))
    if (idleService && m?.action === 'monitor-start' && !m.renew && m.startup !== 'checking')
      options.push({ action: 'monitor-start', label: '仅在使用客户端时同步' })
    if (idleService && m?.configure) options.push({ action: 'monitor-configure', label: '设置客户端同步地址' })
    if (has('background-remove')) options.push({ action: 'background-remove', label: '移除开机同步设置' })
    const active = b.automatic && !['stopped', 'stopping', 'rejected', 'invalid', 'stale', 'unavailable'].includes(b.state)
    return { ...unknown, status: b.status, info: b.info, receipt: b.receipt, recent: b.reporting,
      waiting: b.pending, delay: b.delay, primary, options,
      behavior: active ? '随 Windows 启动，退出客户端后也会继续。' :
        idleService ? '恢复同步后，重启电脑也会继续。' : '' }
  }
  if (!m) return b?.requirement ? { ...unknown, status: b.status, info: b.info } : unknown
  const firstUse = m.startup === 'setup' || m.state === 'unconfigured'
  const canStart = m.action === 'monitor-start' && m.startup !== 'checking'
  const allowService = b?.actions.includes('background-enable') && m.revision === b.revision && canStart
  // Recommend a machine-wide opt-in on a new installation only. A known
  // account, an unreadable preference, or an existing grant is not a new one.
  const preferService = !!allowService && firstUse && m.startup === 'setup' && !m.renew
  let status = m.status
  let info = m.info
  let primary: SyncChoice | undefined
  if (preferService) {
    primary = start('background-enable')
    info = '自动查找服务器。请在 Windows 窗口确认，管理员批准后开始同步。'
  } else if (m.waiting) {
    if (m.compare) primary = compare('monitor-compare')
  } else if (m.action === 'monitor-stop') {
    primary = pause('monitor-stop')
    if (m.approved) {
      status = m.recent ? '同步中' : m.receipt ? '等待新数据' : '已批准'
      info = m.recent ? '服务器已收到数据，可能包含之前暂存的记录。' : '等待服务器确认收到新数据。'
    }
  } else if (m.renew && m.configure) {
    primary = { action: 'monitor-configure', label: '重新申请' }
  } else if (canStart) {
    primary = start('monitor-start')
    if (firstUse && (b?.requirement === 'core' || b?.requirement === 'unattended')) info = b.info
  } else if (m.startup === 'checking') {
    status = '正在读取设置'
    info = '使用现有设置继续，不会重复申请。'
  }
  if (m.waiting && m.action === 'monitor-stop') options.push({ action: 'monitor-stop', label: '停止等待' })
  if (m.configure && !m.renew && m.startup !== 'checking')
    options.push({ action: 'monitor-configure', label: '手动填写服务器地址' })
  if (preferService) options.push({ action: 'monitor-start', label: '仅在使用客户端时同步' })
  else if (allowService && !m.renew) options.push({ action: 'background-enable', label: '设置开机同步' })
  else if (m.approved && !m.probing && b?.actions.includes('background-switch'))
    options.push({ action: 'background-switch', label: '改为退出后继续同步' })
  if (m.startup === 'on' || m.startup === 'off' || m.startup === 'ask') {
    const checked = m.startup === 'on'
    options.push({ action: checked ? 'monitor-startup-off' : 'monitor-startup-on', label: '打开客户端时自动同步', checked })
  }
  const behavior = preferService ? '随 Windows 启动，退出客户端后也会继续。'
    : m.startup === 'on' ? '退出客户端后暂停，下次打开时自动恢复。' : '可最小化到托盘。退出客户端后，只有 VPN 继续运行。'
  return { status, info, behavior, primary, options, firstUse, receipt: m.receipt,
    server: m.server, recent: m.recent, waiting: m.waiting, startup: m.startup }
}
