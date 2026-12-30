import { ui } from './locale.ts'
import { display } from './preferences.ts'

export type Rule = 'sustained_derp' | 'path_changes' | 'heartbeat_rtt' | 'inbound_gaps' | 'key_expiry' | 'report_silent' | 'relay_health' | 'relay_usage'
export type Decision = 'ack' | 'mute_hour' | 'mute_day' | 'unmute'
export interface AlertSource { subject: string; source: string; agent?: string; peer?: string; target?: string }
export interface Policy { derp_seconds: number; rtt_ms: number; loss_percent: number; switch_count: number; watch: string[] }
export interface Proof {
  from: number; through: number; expires: number; value: number
  total?: number; threshold?: number; reference?: number; path?: string
}
export interface Incident {
  rule: Rule; subject: string; id: string; revision: number; opened: number; ack?: number; muted_until?: number
  latest: Proof; closed?: number; reason?: 'configured' | 'recovered' | 'replaced'; resolution?: Proof; name: AlertSource
}
export interface AlertView {
  managed: boolean; now: number; last: number; limited: boolean; version: string; revision: number
  sources: AlertSource[]; events: Incident[]; policy: Policy
  delivery: { host?: string; enabled: boolean; fingerprint?: string; changed: boolean; last?: 'failed' | 'sent'; at?: number }
}
export type Bucket = 'attention' | 'handled' | 'expired' | 'history'
export const words = (zh: string, en: string) => display.locale === 'en' ? en : zh

// No diagnostic can assert a root cause or interpret a stale record as recovery.
export const explanation = (rule: Rule) => {
  const t = words
  switch (rule) {
    case 'heartbeat_rtt': return [t('心跳延迟升高','Elevated heartbeat RTT'), t('同一路径连续三次高于历史 P95 的两倍，且达到延迟阈值。','Three heartbeats on one path exceeded twice its baseline P95 and met the RTT threshold.'), t('和另一端同期的路径、收发及抖动对照。心跳不能代表应用耗时。','Compare paths, traffic and jitter at the other end. Heartbeats do not measure application response time.')]
    case 'inbound_gaps': return [t('入站估算丢包偏高','Elevated inbound gap rate'), t('最近三个连续入站区间累计至少 100 个已结算序号。','At least 100 settled positions across three consecutive inbound intervals.'),t('对照另一端的发送计数和链路变化。这是隧道缺口估算，无法确定业务丢包率。','Compare peer transmission and path changes. Gaps in tunnel sequence numbers cannot establish application loss.')]
    case 'sustained_derp': return [t('直连后持续中继','Sustained DERP after direct'),t('曾有直连收发。切换事件与连续中继计数一致。','Prior direct traffic, a matched path change and continuous relay counters.'),t('查看两端路径与延迟。首次协商和空闲已排除，中继本身不等于通信中断。','Compare paths and latency at both ends. Initial negotiation and idle time are excluded. A relay can still be healthy.')]
    case 'path_changes': return [t('路径频繁切换','Frequent path changes'),t('连续活跃窗口内，计数变化与实际路径切换事件逐一对应。','Each transition matches a selection event and real traffic in a continuous active window.'),t('比较同一采集器的其他链路，核对切换时网络是否变化。单端无法确认根因。','Check other links from this collector and local network changes. One side cannot establish cause.')]
    case 'report_silent': return [t('采集器上报中断','Collector has stopped reporting'),t('已关注的常驻采集器超过等待时限，接收端没有收到新批次。','No recent delivery from a collector you marked as persistent.'),t('检查进程、授权及离线队列。没有上报不能证明 VPN 离线。','Check the process, grant and offline queue. Report silence cannot establish VPN availability.')]
    case 'key_expiry': return [t('设备密钥到期提醒','Device key expiry'),t('来自最近一次有效设备状态。','Based on the latest valid device status.'),t('核对设备是否仍在使用，按需重新认证。过期不能证明线路故障。','Check whether the device is in use. Reauthenticate if needed. Expiry says nothing about transport quality.')]
    case 'relay_health': return [t('中继健康检查','Relay health check'),t('来自独立管理器最近的本地检查或心跳记录。','Based on the independent manager’s local check or heartbeat.'),t('检查 Runner 心跳、登录和成员验证。单点检查不能证明所有客户端均不可达。','Check the runner, login and membership verification. A single check cannot show reachability from all clients.')]
    case 'relay_usage': return [t('中继配额提醒','Relay usage threshold'),t('本计费周期内已核对的中继转发计数达到阈值。','Verified relay counters in this billing cycle reached a threshold.'),t('请在私有中继核对统计方向、重置和缺口。转发计数与供应商账单可能不同。','Check direction, resets and gaps on Private relays. Forwarding counters can differ from billed traffic.')]
    default: return [ui('未知'), '', '']
  }
}

export function bucket(event: Incident, now: number): Bucket {
  if (event.closed) return 'history'
  if (event.latest.expires <= now || event.latest.through > now) return 'expired'
  if ((event.muted_until || 0)>now || event.ack) return 'handled'
  return 'attention'
}

export function status(event: Incident, now: number): string {
  const t = words
  switch (bucket(event,now)) {
    case 'history':
      if (event.reason === 'recovered' && event.resolution) return t('已恢复','Recovered')
      if (event.reason === 'configured') return t('规则已变更','Rule changed')
      return t('观测区间已变更','Observation window changed')
    case 'expired': return t('证据已过期','Stale evidence')
    case 'handled': return (event.muted_until || 0)>now ? t('静默中','Muted') : t('已确认','Acknowledged')
    case 'attention': return t('待处理','Needs attention')
  }
}

export function reading(rule: Rule,p: Proof): string {
  const t=words
  switch (rule) {
    case 'sustained_derp': return p.path==='derp' ? 'DERP · '+p.value+' s' : t('已观测到直连','Direct traffic observed')
    case 'path_changes': return p.value+t(' 次切换',' changes')+' · '+Math.floor((p.through-p.from)/1000)+' s'
    case 'heartbeat_rtt': return (p.value/1000).toFixed(1)+' ms · P95 '+((p.reference ?? 0)/1000).toFixed(1)+' ms'
    case 'inbound_gaps': return p.total ? (100*p.value/p.total).toFixed(2)+'% · '+p.value+' / '+p.total : ui('未知')
    case 'report_silent': return p.value+' s · '+t('阈值 ','limit ')+p.threshold+' s'
    case 'key_expiry': return p.value===0 ? t('密钥已到期','Key expired') : t('剩余约 ','About ')+Math.ceil(p.value/3600)+t(' 小时',' h remaining')
    case 'relay_usage': return (p.value===100?'≥':'')+p.value+'% · '+t('有效覆盖 ','coverage ')+p.total+' s'
    case 'relay_health': return [t('运行中','Running'),t('服务不可用','Unavailable'),t('验证未通过','Unverified'),t('配置冲突','Conflict'),t('需要登录','Sign-in needed'),t('心跳过期','Heartbeat overdue')][p.value] || ui('未知')
    default: return ui('未知')
  }
}

// Associate only still-current evidence from the same authenticated capture.
// Different entity names, observations from other machines or a common wall
// minute alone are insufficient. R01 uses pairwise 30 second proximity.
export function related(e: Incident, all: Incident[], now: number): Incident[] {
  if (!e.name.agent || !e.name.target || e.closed || e.latest.expires<=now || e.latest.through>now) return []
  const valid=all.filter(x=>x.id!==e.id && x.name.agent===e.name.agent && x.name.target &&
    !x.closed && x.latest.expires>now && x.latest.through===e.latest.through)
  if (e.rule==='sustained_derp') {
    const list=[e,...valid.filter(x=>x.rule===e.rule && x.subject!==e.subject)]
    list.sort((a,b)=>a.latest.from-b.latest.from)
    for(let i=0;i<list.length;) {
      let end=i+1
      while(end<list.length && list[end].latest.from-list[i].latest.from<=30000)end++
      const group=list.slice(i,end)
      if(group.includes(e))return group.filter(x=>x!==e)
      i=end
    }
  }
  if (e.rule==='heartbeat_rtt'||e.rule==='inbound_gaps') {
    return valid.filter(x=>x.subject===e.subject&&x.latest.path===e.latest.path&&x.rule===(e.rule==='heartbeat_rtt'?'inbound_gaps':'heartbeat_rtt'))
  }
  return []
}

export const confidence = (e: Incident) => e.rule==='key_expiry'||e.rule==='report_silent'||
  e.rule==='relay_usage' ? words('观测可信度高','High observation confidence') : words('观测可信度中等','Medium observation confidence')

export function alertLink(e: Incident) {
  if (e.rule==='relay_health'||e.rule==='relay_usage') return '#derp'
  if (!e.name.target) return '#collectors'
  const agent=/^[lfe]c-[0-9a-f]{32}$/.test(e.name.agent || '') ? e.name.agent : 'primary'
  return '#topology/'+agent+'/'+encodeURIComponent(e.name.target)
}
