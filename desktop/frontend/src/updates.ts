import { observerVersion } from '../../../ui/observer.ts'

export type UpdateAction = 'update-check' | 'update-on' | 'update-off' | 'update-download' | 'update-open' | 'update-cancel'
export interface Updates {
  phase: string; revision: string; automatic: boolean; channel?: string; latest?: string
  bytes?: number; received?: number; checked?: number
}

const channels: Record<string, string> = { preview: '开发预览', stable: '正式版', beta: 'Beta' }
const labels: Record<string, string> = {
  offline: '使用离线安装包', idle: '尚未检查', checking: '正在核对发布清单', current: '已是当前版本',
  available: '发现新版本', downloading: '正在下载并验签', ready: '完整安装包已验签', opening: '正在复核文件',
  opened: '已请求打开向导', rejected: '验签未通过', expired: '版本或有效期不符合要求',
  unreachable: '未能连接发布源', 'local-error': '本机检查未通过', cancelled: '已取消', saving: '正在保存设置',
}
const information: Record<string, string> = {
  offline: '此安装包没有配置在线发布源。请从原发布方获取已签发的完整安装包，打开后按向导更新。',
  rejected: '已阻止使用这个文件。请从可信发布方核对安装包和签名。',
  expired: '请核对系统时间或稍后重新检查。客户端不会自动回退版本。',
  unreachable: '请检查网络后重试。当前安装保持不变。',
  'local-error': '请核对本机磁盘、目录权限和更新设置。当前安装保持不变。',
  ready: '打开前会再次验签。安装和服务切换仍需在向导中确认。',
  opened: '请在安装向导中继续。完成后重新打开客户端核对版本。',
}

export function updateView(v?: Updates, at?: string) {
  if (!v || typeof v.phase !== 'string' || !Object.hasOwn(labels, v.phase)) return
  const phase = v.phase
  const offline = phase === 'offline' || (phase === 'local-error' && !v.revision)
  const channel = typeof v.channel === 'string' && Object.hasOwn(channels, v.channel) ? channels[v.channel] : ''
  if (!offline && (!channel || typeof v.automatic !== 'boolean' || typeof v.revision !== 'string' || !/^[A-Z2-7]{26,64}$/.test(v.revision))) return
  const latest = observerVersion(v.latest)
  const bytes = v.bytes ?? 0
  const received = v.received ?? 0
  const transfer = ['available', 'downloading', 'ready', 'opening', 'opened'].includes(phase)
  const channelMatches = v.channel === 'preview' ? !latest.startsWith('v')
    : v.channel === 'beta' ? latest.includes('-beta.') : latest.startsWith('v') && !latest.includes('-')
  if (transfer && (!latest || !channelMatches || !Number.isSafeInteger(bytes) || bytes < 1 || bytes > 268500992 ||
      !Number.isSafeInteger(received) || received < 0 || received > bytes)) return
  const checked = typeof v.checked === 'number' && Number.isSafeInteger(v.checked) && v.checked > 0 &&
    v.checked * 1000 <= Date.parse(at ?? '') ? new Date(v.checked * 1000).toLocaleString('zh-CN', { hour12: false }) : ''
  return {
    revision: v.revision, offline, channel, checked, latest: transfer ? latest : '',
    label: labels[phase], info: information[phase] || '检查时仅读取版本清单。下载和安装需分别确认。',
    busy: ['checking', 'saving', 'downloading', 'opening'].includes(phase),
    canCancel: phase === 'checking' || phase === 'downloading', automatic: !offline && v.automatic,
    download: phase === 'available', open: phase === 'ready', current: phase === 'current',
    size: transfer ? (bytes / 1048576).toFixed(1) + ' MiB' : '',
    percent: phase === 'downloading' ? Math.min(100, Math.floor(received * 100 / bytes)) : undefined,
  }
}
