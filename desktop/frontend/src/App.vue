<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import {
  Activity, ArrowDown, ArrowDownToLine, ArrowUp, Check, ChevronRight,
  CircleAlert, CircleHelp, Clock3, Cpu, FileCheck2, Fingerprint, FolderOpen, FolderPlus,
  HardDrive, Inbox, Info, KeyRound, LayoutDashboard, LoaderCircle, Monitor, Network,
  PanelLeftClose, PanelLeftOpen, Power, Radio, RefreshCw, Send, Server, Shield, ShieldCheck,
  SlidersHorizontal, Stethoscope, Unplug, UsersRound, X,
} from '@lucide/vue'
import { controlView, monitorView, responseText, summarize, type LocalAction, type MonitorAction, type Report } from './model'
import ConnectionPanel from './ConnectionPanel.vue'
import { backgroundView, serviceLabels, type BackgroundAction } from './background'
import { updateView, type UpdateAction } from './updates'
import { pathPanel, type PathAction } from './paths'
import PacketCheck from './PacketCheck.vue'
import RelayCheck from './RelayCheck.vue'
import { surveyPanel, type SurveyAction } from './survey'
import CachedNetwork from './CachedNetwork.vue'
import { packetPanel, type CheckAction } from './packet'
import QualitySummary from './QualitySummary.vue'
import HelpPage from './HelpPage.vue'
import DeviceDirectory from './DeviceDirectory.vue'
import ProbeTrend from '../../../ui/ProbeTrend.vue'
import { bytes, connectionView, intervalSummary, machineLabel, recentLinkEvents } from './links'
import { previewsFor, recordLinks, type History } from './quality'
import observerLogo from '../../../web/public/observer.svg?no-inline'

const data = shallowRef<Report>()
const error = ref(false)
const loading = ref(false)
const view = computed(() => summarize(data.value))
const controls = computed(() => controlView(data.value))
const localName = computed(() => machineLabel(data.value, !!controls.value))
const localStatus = computed(() => controls.value ? '本机控制' : '只读检查')
const monitor = computed(() => monitorView(data.value))
const boot = computed(() => backgroundView(data.value?.background, data.value?.at))
const updates = computed(() => updateView(data.value?.updates, data.value?.at))
// Only the visibility of a generic introduction is stored in the WebView.
// Credentials, server selection and consent belong exclusively to the native client.
const introKey = 'observer.monitor.intro-dismissed'
const introHidden = ref(false)
try { introHidden.value = window.localStorage.getItem(introKey) === '1' } catch { /* Storage can be disabled. */ }
function hideIntro() {
  introHidden.value = true
  try { window.localStorage.setItem(introKey, '1') } catch { /* Dismiss for this window only. */ }
}
function setupMonitor() {
  navigate('monitor')
  void control('monitor-start')
}
// Only verified control of a running managed service permits showing local links.
const managed = computed(() => !!controls.value && view.value.connected)
const links = computed(() => connectionView(data.value, managed.value))
const transport = computed(() => pathPanel(data.value, links.value))
const packet = computed(() => packetPanel(data.value, controls.value?.revision))
const survey = computed(() => surveyPanel(data.value, packet.value))
const relayTab = ref(false)
watch(survey, value => { if (!value) relayTab.value = false })
const previews = computed(() => previewsFor(data.value, links.value, monitor.value))
const history = shallowRef<History>()
watch(data, snapshot => {
  history.value = recordLinks(history.value, links.value, snapshot?.at)
}, { flush: 'sync' })
const recentActivity = computed(() => {
  if (!links.value || !history.value || !data.value) return
  const items = links.value.rows.map(row => ({ row, label: row.name }))
  const paths = new Set(recentLinkEvents(items, data.value.at).map(event => event.slot)).size
  const presence = items.filter(({ row }) => history.value?.traces.get(row.slot)?.changes.length).length
  return paths || presence ? { paths, presence } : undefined
})
// Keep navigation available even when the entire snapshot must be withheld.
// Only render fixed explanations here. Never fall back to raw peer data.
const connectionHint = computed(() => {
  if (error.value) return '无法读取本机状态。请刷新重试。'
  const snapshot = data.value
  if (!snapshot) return '正在检查本机服务和网络状态。'
  if (snapshot.service.state === 'missing') return '未检测到本机服务。请先核对 Windows Full 的安装状态。'
  if (snapshot.service.state !== 'running') return '尚未确认本机服务正在运行。请在诊断中查看服务状态。'
  if (view.value.existing) return '当前服务位于其他目录，无法核实 Windows Full 身份。请先核对服务位置。'
  if (!view.value.connected) {
    switch (snapshot.network.state) {
      case 'NeedsLogin': return '请先在本机登录。连接成功后将自动显示对端。'
      case 'NeedsMachineAuth': return '正在等待设备批准。入网后将自动显示对端。'
      case 'Starting': return 'VPN 正在连接，连接成功后将自动显示对端。'
      case 'Stopped': return '本机 VPN 已停止。连接后可以查看本机与其他设备的收发情况。'
      default: return '暂时无法确认本机的 VPN 连接状态。请在诊断中核对登录和网络状态。'
    }
  }
  if (!view.value.signed) return '尚未核实本机驱动。请在诊断中检查 Wintun 文件和签名。'
  if (!managed.value) return 'VPN 已连接，尚未核实 Windows Full 服务与当前登录用户。'
  return 'VPN 已连接，本次未能核实对端明细。请刷新重试，无需开启主动测量。'
})
const pages = [
  { key: 'overview', title: '本机概览', icon: LayoutDashboard },
  { key: 'connections', title: '对端连接', icon: Network },
  { key: 'devices', title: '网络设备', icon: Monitor },
  { key: 'monitor', title: '监控采集', icon: Radio },
  { key: 'files', title: '文件与共享', icon: FolderOpen },
  { key: 'settings', title: 'VPN 设置', icon: SlidersHorizontal },
  { key: 'diagnostics', title: '诊断与版本', icon: Stethoscope },
  { key: 'help', title: '帮助', icon: CircleHelp },
] as const
type Page = typeof pages[number]['key']
const section = ref<Page>('overview')
const initialChanges = ref<'events' | 'presence'>()
const title = computed(() => pages.find(p => p.key === section.value)!.title)
const heading = ref<HTMLHeadingElement>()
const compact = window.matchMedia('(max-width: 890px)')
const folded = ref(compact.matches)
const followWidth = () => { folded.value = compact.matches }
const traffic = computed(() => links.value && intervalSummary(links.value))
const seconds = computed(() => links.value?.seconds ? Math.round(links.value.seconds * 10) / 10 : undefined)
const transfers = [
  { key: 'sent', label: '发送', icon: ArrowUp },
  { key: 'received', label: '接收', icon: ArrowDown },
] as const
const pending = ref<LocalAction | MonitorAction | BackgroundAction | UpdateAction | PathAction | CheckAction | SurveyAction>()
const checkingReceiver = computed(() =>
  (pending.value === 'monitor-start' && monitor.value?.configure &&
    (monitor.value.startup === 'setup' || data.value?.monitor?.state === 'unconfigured')) ||
  (pending.value === 'monitor-configure' && data.value?.setup === true))
const message = ref('')
const pathAction = ref(false)
const packetAction = ref(false)
const surveyAction = ref(false)
const surveying = computed(() => !!pending.value?.startsWith('survey:'))
const checking = computed(() => surveying.value || !!pending.value?.startsWith('packet:'))
const checkFeedback = computed(() => section.value === 'diagnostics' &&
  (relayTab.value ? surveyAction.value && survey.value : packetAction.value && packet.value))
const canceling = ref(false)
let activeCheck = ''
async function cancelCheck() {
  const revision = activeCheck
  if (!revision || !checking.value || canceling.value) return
  canceling.value = true
  try {
    const kind = surveying.value ? 'survey' : 'packet'
    const result = await window.go?.main?.Desktop?.Control(kind === 'survey' ? 'survey-cancel' : 'packet-cancel', revision)
    if (result !== kind + '-canceling' && revision === activeCheck) canceling.value = false
  } catch {
    if (revision === activeCheck) canceling.value = false
  }
}
const pathFeedback = computed(() => pathAction.value && section.value === 'connections' && transport.value ?
  (pending.value ? '请在 Windows 本机确认操作。' : message.value) : '')
const background = ref(false)
const busy = computed(() => (loading.value && !background.value) || !!pending.value)
const checked = computed(() => data.value ? new Date(data.value.at).toLocaleTimeString('zh-CN', { hour12: false }) : '未检查')
let refresh: number | undefined
let followUp: number | undefined
let quickChecks = 0
let offeredSetup = false
let current = true
let generation = 0
let offTray: (() => void) | undefined
let requested = ''
function navigate(page: Page, changes?: 'events' | 'presence') {
  if (section.value !== page && checking.value) void cancelCheck()
  if (section.value !== page && !pending.value) message.value = ''
  initialChanges.value = changes
  section.value = page
  void nextTick(() => {
    if (!current || document.hidden || section.value !== page) return
    window.scrollTo(0, 0)
    heading.value?.focus({ preventScroll: true })
  })
}
function trayRequest(action: unknown) {
  if (!current || typeof action !== 'string' || pending.value ||
      !['overview', 'connections', 'files', 'settings', 'monitor', 'diagnostics', 'devices', 'connect', 'disconnect', 'login', 'login-key', 'logout', 'account-switch', 'exit-choose', 'exit-clear'].includes(action)) return
  requested = action
  if (!document.hidden && !loading.value) void inspect()
}
async function dispatchTray() {
  const action = requested
  requested = ''
  await nextTick()
  if (document.hidden || !current || busy.value) return
  const page = pages.find(p => p.key === action)
  // Page shortcuts only navigate. In particular the native directory is
  // embedded in the device page and never consumes a control revision.
  if (page) return navigate(page.key)
  // A command must still be available on the new view. Never turn a stale
  // "connect" into "disconnect", even if the connection changed meanwhile.
  if (!document.hasFocus() || !controls.value || !data.value?.controls?.actions.includes(action)) {
    message.value = '当前状态已变化或窗口未激活，请在窗口中复核后再操作。'
    return
  }
  if (action.startsWith('exit-') || action === 'logout' || action === 'account-switch') navigate('settings')
  if (['login', 'login-key', 'connect', 'disconnect'].includes(action)) navigate('overview')
  await control(action as LocalAction)
}
function poll() {
  if (!document.hidden) void inspect('', true)
}
async function inspect(feedback = '', silent = false) {
  if (!current || document.hidden || pending.value || loading.value) return
  clearTimeout(followUp)
  const started = generation
  // A background read must not disable every button, trigger hover
  // transitions, blank the view or resize the window while awaiting IPC.
  background.value = silent && !!data.value
  const oldNotice = message.value
  if (!background.value) message.value = feedback
  loading.value = true
  try {
    const api = window.go?.main?.Desktop
    if (!api) throw new Error()
    const result = await api.Inspect()
    if (!current || document.hidden || started !== generation) return
    if (!result?.network || !result.service || !result.platform || !Number.isFinite(Date.parse(result.at))) throw new Error()
    if (background.value && message.value === oldNotice) message.value = ''
    data.value = result
    error.value = false
  } catch {
    if (!current || document.hidden || started !== generation) return
    data.value = undefined
    message.value = ''
    error.value = true
  } finally {
    loading.value = false
    background.value = false
    if (current && !document.hidden) {
      if (started !== generation) void inspect()
      else if (requested) void dispatchTray()
      else if (!error.value && data.value?.setup === true && monitor.value?.configure && !offeredSetup) {
        // Only the native window can select or enter a receiver. Opening it
        // once cannot enroll the machine or approve a collector.
        offeredSetup = true
        navigate('monitor')
        void control('monitor-configure')
      }
      else if (section.value === 'diagnostics' && updates.value?.busy) followUp = window.setTimeout(poll, 2000)
      else if (monitor.value && (monitor.value.startup === 'checking' || ['starting', 'stopping'].includes(data.value?.monitor?.state ?? ''))) {
        // A brief, bounded follow-up for slow process creation/teardown.
        // Never repeat a command or overlap a manual inspection.
        if (quickChecks < 5) {
          quickChecks++
          followUp = window.setTimeout(poll, 2000)
        }
      } else if ((data.value?.setup && !monitor.value) || data.value?.monitor?.state === 'waiting') {
        quickChecks = 0
        followUp = window.setTimeout(poll, 5000)
      } else quickChecks = 0
    }
  }
}
async function control(action: LocalAction | MonitorAction | BackgroundAction | UpdateAction | PathAction | CheckAction | SurveyAction) {
  const c = action.startsWith('update-') ? updates.value : action.startsWith('background-') ? boot.value : action.startsWith('monitor-') ? monitor.value : controls.value
  const api = window.go?.main?.Desktop
  if (!current || document.hidden || busy.value || !c?.revision || !api) return
  pathAction.value = action.startsWith('path:')
  packetAction.value = action.startsWith('packet:')
  surveyAction.value = action.startsWith('survey:')
  if (loading.value) {
    // Inspect consumes a one-use revision. Never replay this click on a
    // different device, profile, or command after an asynchronous read.
    message.value = '正在更新本机状态，暂未执行操作。更新后请再点一次。'
    return
  }
  const started = generation
  clearTimeout(followUp)
  quickChecks = 0
  pending.value = action
  if (packetAction.value || surveyAction.value) activeCheck = c.revision
  message.value = ''
  let result: unknown
  try {
    result = await api.Control(action, c.revision)
  } catch {
    result = 'unconfirmed'
  } finally {
    pending.value = undefined
    activeCheck = ''
    canceling.value = false
    if (current && !document.hidden) {
      await inspect(started === generation ? responseText(result) : '')
    }
  }
}

function wake() {
  if (!document.hidden) void inspect()
  else {
    void cancelCheck()
    clearTimeout(followUp)
    quickChecks = 0
    generation++
    message.value = ''
    data.value = undefined
    error.value = false
  }
}
onMounted(() => {
  offTray = window.runtime?.EventsOn?.('observer:tray', trayRequest)
  void inspect()
  refresh = window.setInterval(poll, 30000)
  compact.addEventListener('change', followWidth)
  document.addEventListener('visibilitychange', wake)
})
onBeforeUnmount(() => {
  void cancelCheck()
  current = false
  offTray?.()
  compact.removeEventListener('change', followWidth)
  clearTimeout(followUp)
  clearInterval(refresh)
  document.removeEventListener('visibilitychange', wake)
})
const presenceLabels = ['在线', '离线', '密钥过期']
const pathLabels = ['IPv4 直连', 'IPv6 直连', '设备中继', '路径未确认', 'DERP 中继']
const metrics = [
  { icon: Network, name: '可见对端', tip: '本机状态中可见的设备' },
  { icon: Activity, name: '活跃对端', tip: '核心报告活跃且密钥有效' },
  { icon: KeyRound, name: '密钥过期', tip: '仍在可见列表中的过期设备' },
]
function exportReport() {
  if (!data.value || busy.value) return
  const v = view.value
  const rows = [
    'Observer Desktop · 本机检查', '时间　' + data.value.at, v.system,
    '系统架构　' + v.native, '程序架构　' + v.process, '服务　' + v.service, '位置　' + v.placement,
    '服务启动方式　' + v.startup, '核心报告版本　' + v.core,
    '桌面版本　' + v.desktop, '本机升级状态　' + v.upgrade,
    '网络　' + v.network, 'Wintun 0.14.1　' + v.digest, '签名　' + v.signature,
    ...metrics.map((m, i) => m.name + '　' + (v.counts[i] ?? '未知')),
    ...(v.paths ? v.paths.map((count, i) => pathLabels[i] + '　' + count) : ['活跃链路　未核验']),
    '上报授权　' + (monitor.value?.registration ?? '未核验'),
    ...(monitor.value ? ['本窗口采集　' + monitor.value.status, '最近批次回执　' + (monitor.value.receipt || '未确认'), '服务端版本　' + monitor.value.server] : []),
  ]
  const url = URL.createObjectURL(new Blob(['\uFEFF' + rows.join('\r\n')], { type: 'text/plain;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = 'observer-local-check.txt'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 2000)
}
</script>

<template>
  <aside id="sidebar" class="rail" :class="{ folded }">
    <div class="brand" title="Tailnet Observer · Windows Full">
      <img :src="observerLogo" width="38" height="38" alt="" />
      <div>Tailnet <span>Observer</span><small :title="'桌面版本 · ' + view.desktop">Windows Full<template v-if="view.desktop !== '未知'"> · {{ view.desktop }}</template></small></div>
    </div>
    <nav aria-label="本机功能">
      <button v-for="item in pages" :key="item.key" :title="item.title" :aria-label="item.title"
        :aria-current="section === item.key ? 'page' : undefined" @click="navigate(item.key)">
        <component :is="item.icon"/><span>{{ item.title }}</span>
      </button>
    </nav>
    <div class="rail-foot" :title="localName + ' · ' + localStatus">
      <div class="local" role="group" :aria-label="localName + ' · ' + localStatus">
        <Monitor aria-hidden="true"/><span><bdi>{{ localName }}</bdi><small>{{ localStatus }}</small></span>
      </div>
    </div>
  </aside>
  <main :class="{ wide: folded }">
    <header>
      <div class="headline">
        <button class="collapse" aria-controls="sidebar" :aria-expanded="!folded" :title="folded ? '展开侧边栏' : '折叠侧边栏'"
          :aria-label="folded ? '展开侧边栏' : '折叠侧边栏'" @click="folded = !folded">
          <PanelLeftOpen v-if="folded"/><PanelLeftClose v-else/>
        </button>
        <h1 ref="heading" tabindex="-1">{{ title }}</h1>
      </div>
      <div class="actions">
        <span title="每 30 秒自动更新">更新于 {{ checked }}</span>
        <button @click="inspect()" :disabled="busy" aria-label="刷新" title="刷新本机状态">
          <RefreshCw :class="{ spin: loading && !background }"/><span>刷新</span>
        </button>
        <button @click="exportReport" :disabled="!data || busy" aria-label="导出脱敏摘要" title="导出脱敏摘要，不含设备名称、地址或凭据">
          <ArrowDownToLine/><span>导出摘要</span>
        </button>
      </div>
    </header>
    <p v-if="(pending || message) && !pathFeedback && !checkFeedback" class="notice toast" role="status" aria-live="polite">
      <LoaderCircle v-if="pending" class="spin"/><Info v-else/>
      {{ checkingReceiver ? '正在核对接收端，请在本机窗口确认。' : pending ? '请在 Windows 本机确认操作。' : message }}
      <button v-if="!pending" aria-label="关闭提示" @click="message = ''"><X/></button>
    </p>
    <div class="page" :data-page="section">
      <p v-if="data?.setup && !monitor && !boot?.installed && (section === 'overview' || section === 'monitor')" class="notice" role="status">
        安装向导 · 配置监控<br>
        {{ view.connected ? '等待核实 Full 服务和当前登录用户。' : '请先登录并连接 Tailscale。连接成功后将打开接收端选择窗口。' }}
      </p>
      <section v-if="monitor?.startup === 'setup' && section === 'overview' && !data?.setup && !introHidden"
        class="startup-offer" aria-labelledby="monitor-intro">
        <div>
          <h3 id="monitor-intro"><Radio/>要开启本机监控采集吗？</h3>
          <p>启动时会自动查找当前网络的接收端。确认设备并获批后，上报节点和链路信息。</p>
        </div>
        <div class="inline-actions">
          <button :disabled="busy" @click="hideIntro">暂不开启</button>
          <button class="primary" :disabled="busy" @click="setupMonitor">启动采集</button>
        </div>
      </section>
      <section v-else-if="monitor?.startup === 'ask' && (section === 'overview' || section === 'monitor') && !data?.setup"
        class="startup-offer" aria-labelledby="startup-question">
        <div>
          <h3 id="startup-question"><Radio/>打开客户端时自动采集吗？</h3>
          <p>仅对当前账号和接收端生效。核实授权后上报节点与链路信息，不会自动测量或共享文件。</p>
        </div>
        <div class="inline-actions">
          <button :disabled="busy" @click="control('monitor-startup-off')">保持手动</button>
          <button class="primary" :disabled="busy" @click="control('monitor-startup-on')">开启自动采集</button>
        </div>
      </section>
      <template v-if="section === 'overview'">
        <section class="network" :class="{ online: view.connected, failed: error }" aria-label="本机连接">
          <div class="connection">
            <div class="status" aria-live="polite">
              <div class="signal">
                <Shield aria-hidden="true"/>
                <component :is="error ? CircleAlert : loading && !data ? LoaderCircle : view.connected ? Check : Unplug" :class="{ spin: loading && !data }"/>
              </div>
              <div>
                <p class="service-label"><i/>{{ controls ? 'Windows Full' : '本机' }} · VPN</p>
                <h2>{{ error ? '检查不可用' : loading && !data ? '正在检查' : view.network }}</h2>
              </div>
            </div>
            <div v-if="controls" class="session-actions">
              <button v-if="controls.keyLogin" @click="control('login-key')" :disabled="busy">
                <LoaderCircle v-if="pending === 'login-key'" class="spin"/><KeyRound v-else/>使用入网密钥
              </button>
              <button class="primary" :class="{ secondary: controls.primary.action === 'disconnect' }"
                @click="control(controls.primary.action)" :disabled="busy">
                <LoaderCircle v-if="pending === controls.primary.action" class="spin"/><Power v-else/>
                {{ controls.primary.label }}
              </button>
            </div>
          </div>
          <p v-if="!managed" class="hint">{{ error ? '无法读取本机状态。请在桌面客户端中刷新。' : !data ? '正在读取 Windows 服务和本地状态。' :
              view.detail }}</p>
          <div class="metrics">
            <button v-for="(m, i) in metrics" :key="m.name" :title="m.tip" @click="navigate(i === 1 ? 'connections' : 'devices')" :class="{ warn: i === 2 && (view.counts[i] ?? 0) > 0 }">
              <span><component :is="m.icon"/>{{ m.name }}<ChevronRight/></span>
              <strong>{{ view.counts[i] ?? '—' }}</strong>
            </button>
          </div>
        </section>
        <section v-if="links" class="overview-quality" aria-label="本机连接质量">
          <QualitySummary :previews="previews" :monitor="monitor" :busy="busy" :links="links"
            @select="control('monitor-probe')" @details="navigate('monitor')" @connections="navigate('connections')">
            <div v-if="recentActivity" class="recent-activity" role="group" aria-label="近期连接变化">
              近 15 分钟
              <button v-if="recentActivity.presence" @click="navigate('connections', 'presence')">上下线 {{ recentActivity.presence }} 台<ChevronRight/></button>
              <button v-if="recentActivity.paths" @click="navigate('connections', 'events')">路径事件 {{ recentActivity.paths }} 台<ChevronRight/></button>
            </div>
          </QualitySummary>
        </section>
        <div class="overview-grid" v-if="view.connected">
          <section class="traffic-summary">
            <div class="card-head">
              <h3><Activity/>本机收发</h3>
              <span v-if="seconds">最近 {{ seconds }} 秒</span>
            </div>
            <div class="transfer-pair">
              <div v-for="dir in transfers" :key="dir.key" :class="dir.key">
                <p><component :is="dir.icon"/>{{ dir.label }}</p>
                <strong>{{ bytes(traffic?.bytes?.[dir.key]) }}</strong>
                <small>{{ traffic?.packets?.[dir.key]?.toLocaleString('zh-CN') ?? '—' }} 包</small>
              </div>
            </div>
            <p>{{ traffic ? '已计入 ' + traffic.peers + ' / ' + ((links?.rows.length ?? 0) + (links?.more ?? 0)) + ' 个对端'
              : !links || !links.measured ? '暂无可核实的流量计数' : !seconds ? '等待第二次采样' : '暂无可比数据' }}</p>
          </section>
          <section class="paths" aria-label="当前活跃链路">
            <h3><Network/>当前活跃链路</h3>
            <p v-if="!view.paths">尚无可核对的路径数据</p>
            <p v-else-if="view.counts[1] === 0">当前没有活跃对端</p>
            <template v-else>
              <div class="bar" aria-hidden="true">
                <i v-for="(count, i) in view.paths" v-show="count > 0" :key="i" :class="'p' + i" :style="{ flex: count }"/>
              </div>
              <div class="legend">
                <span v-for="(count, i) in view.paths" :key="i"><i aria-hidden="true" :class="'p' + i"/>{{ pathLabels[i] }}<b>{{ count }}</b></span>
              </div>
            </template>
          </section>
        </div>
        <div class="shortcuts">
          <button v-if="view.connected" @click="navigate('connections')"><Network/>查看对端连接<ChevronRight/></button>
          <button v-else @click="navigate('diagnostics')"><Stethoscope/>查看本机诊断<ChevronRight/></button>
          <button @click="navigate('monitor')"><Radio/>监控采集<span class="tag" :class="{ good: boot?.installed ? boot.reporting : monitor?.approved }">{{ boot?.installed ? '后台 · ' + boot.status : monitor?.status || '未核验' }}</span><ChevronRight/></button>
        </div>
      </template>
      <section v-else-if="section === 'connections'" class="connections" aria-label="本机对端连接">
        <ConnectionPanel v-if="links && data" :links="links" :transport="transport" :path-feedback="pathFeedback" :busy="busy" @apply="control" :at="data.at" :history="history" :previews="previews" :initial-changes="initialChanges">
          <template #quality>
            <QualitySummary inline :previews="previews" :monitor="monitor" :busy="busy"
              @select="control('monitor-probe')" @details="navigate('monitor')"/>
          </template>
          <button v-if="controls?.devices" class="device-directory" @click="navigate('devices')"
            title="打开网络设备，查看本机可见的设备、地址和密钥状态">查看全部设备<ChevronRight/></button>
        </ConnectionPanel>
        <div v-else class="connection-hint">
          <div>
            <h3><Network/>对端连接</h3>
            <p aria-live="polite">{{ connectionHint }}</p>
          </div>
          <button v-if="data || error" @click="navigate('diagnostics')"><Stethoscope/>查看本机诊断</button>
        </div>
      </section>
      <template v-else-if="section === 'devices'">
        <section class="device-summary">
          <div class="card-head">
            <h3><Monitor/>可见对端</h3>
            <button class="page-link" @click="navigate('connections')">查看近期通信和路径<ChevronRight/></button>
          </div>
          <div class="presence">
            <div v-for="(name, i) in presenceLabels" :key="name">
              <span><i/>{{ name }}</span><strong>{{ view.presence?.[i] ?? '—' }}</strong>
            </div>
          </div>
          <p v-if="!view.presence" role="status">暂时无法确认设备的在线状态。</p>
        </section>
        <section class="directory" aria-label="网络设备清单">
          <div class="card-head">
            <h3><UsersRound/>设备清单</h3>
            <span v-if="controls?.devices">含本机 · 选中设备可复制地址</span>
          </div>
          <DeviceDirectory v-if="controls?.devices" :revision="controls.revision" @inspect="inspect()"/>
          <div v-else class="directory-hint">
            <p>核实本机 Full 服务、驱动和登录状态后将显示设备清单。</p>
            <button @click="navigate('diagnostics')"><Stethoscope/>查看本机诊断</button>
          </div>
        </section>
      </template>
      <template v-else-if="section === 'monitor' && (monitor || boot)">
      <section v-if="boot" class="monitor" aria-label="开机后台采集">
        <div class="card-head">
          <h3><Cpu/>开机后台采集<span class="tag" :class="{ good: boot.reporting, waiting: boot.pending }">{{ boot.status }}</span></h3>
          <div class="inline-actions">
            <button v-for="a in boot.actions" :key="a" :class="{ primary: a === 'background-compare' || a === 'background-resume' }" :disabled="busy" @click="control(a)">{{ serviceLabels[a] }}</button>
          </div>
        </div>
        <div v-if="boot.installed && !boot.unavailable" class="receipt-strip">
          <div><Power/>随系统启动 <strong>{{ boot.automatic ? '开启' : '关闭' }}</strong></div>
          <div><Clock3/>最近批次回执 <strong>{{ boot.receipt || '未确认' }}</strong></div>
          <div v-if="boot.delay">重试间隔 <strong>{{ boot.delay }} 秒</strong></div>
        </div>
        <p>{{ boot.info }}</p>
        <p v-if="!boot.installed && monitor?.action === 'monitor-stop'">请先停止本窗口采集，再启用后台服务。</p>
        <p v-else-if="!boot.installed && !boot.actions.length">请先确认 Full 已安装、联网且当前用户可管理。</p>
      </section>
      <section v-if="monitor" class="monitor" aria-label="本窗口监控采集">
        <div class="card-head">
          <div aria-live="polite">
            <h3><Radio/>采集状态<span class="tag" :class="{ good: monitor.approved, waiting: monitor.waiting }">{{ monitor.status }}</span></h3>
          </div>
          <div class="inline-actions">
            <button v-if="monitor.configure" :class="{ primary: monitor.renew }" :disabled="busy" @click="control('monitor-configure')"><Server/>配置监控</button>
            <button v-if="monitor.compare" class="primary" :disabled="busy" @click="control('monitor-compare')"><Fingerprint/>核对申请</button>
            <button v-if="monitor.action && monitor.label" :class="{ primary: monitor.action === 'monitor-start' && !monitor.renew }" :disabled="busy" @click="control(monitor.action)">{{ monitor.label }}</button>
          </div>
        </div>
        <div class="receipt-strip">
          <div><ShieldCheck/>上报授权 <strong>{{ monitor.registration }}</strong></div>
          <div><Clock3/>最近批次回执 <strong>{{ monitor.receipt || '未确认' }}</strong></div>
          <div><Server/>服务端版本 <strong>{{ monitor.server }}</strong></div>
        </div>
        <p>{{ monitor.info }}</p>
        <div v-if="monitor.startup === 'on' || monitor.startup === 'off'" class="preference startup-setting">
          <div>
            <h3>随客户端启动采集</h3>
            <p id="startup-hint">{{ monitor.startup === 'on'
              ? '下次打开客户端时，核实授权后恢复被动采集。停止本次采集会保留此设置。'
              : '打开客户端后手动启动。开启后仅适用于当前账号和接收端。' }}</p>
          </div>
          <button role="switch" aria-label="随客户端启动采集" aria-describedby="startup-hint"
            :aria-checked="monitor.startup === 'on'" :disabled="busy"
            @click="control(monitor.startup === 'on' ? 'monitor-startup-off' : 'monitor-startup-on')">
            <span aria-hidden="true"/>{{ monitor.startup === 'on' ? '开启' : '关闭' }}
          </button>
        </div>
        <p v-else-if="monitor.startup === 'checking'" role="status">正在核对启动设置…</p>
        <p v-else-if="monitor.startup === 'unavailable'" role="status">无法核实启动设置，请刷新重试。仍可手动操作采集。</p>
        <p v-else-if="(!monitor.startup || monitor.startup === 'setup') && monitor.configure && !monitor.approved">首次配置获批并开始采集后，可以选择随客户端启动。</p>
        <div v-if="monitor.canProbe || monitor.probing || monitor.excluded || monitor.canPassive" class="measurement">
          <div>
            <h3><Activity/>链路测量</h3>
            <p v-if="monitor.excluded">不能测量本机或监控接收端。仍在被动采集，请选择其他在线设备。</p>
            <p v-else-if="monitor.canProbe">被动采集中。可在「对端连接」查看隧道缺口和心跳质量，或选择在线设备加测 ICMP。</p>
            <p v-if="monitor.paired">轮换测量两台设备，共享每小时 12 次上限。已送达的记录可在服务端分别查看。</p>
            <p v-else-if="monitor.probing">正在低频测量{{ links?.measuring ? ' ' + links.measuring : '所选设备' }}。{{ previews[0]?.data ? '服务端链路详情可查看已送达的记录。' : '等待本机 ICMP 结果。仅在满足授权、在线和频率限制时测量。' }}</p>
          </div>
          <div class="inline-actions">
            <button v-if="monitor.canProbe" class="primary" :disabled="busy" @click="control('monitor-probe')">选择测量对端</button>
            <button v-if="monitor.canPair" :disabled="busy" @click="control('monitor-pair')">添加第二台设备</button>
            <button v-if="monitor.canPassive" :disabled="busy" @click="control('monitor-passive')">恢复被动采集</button>
          </div>
        </div>
        <template v-for="({ name, data: result }, slot) in previews" :key="slot">
          <div v-if="result || monitor.paired" class="echo" role="region" :aria-label="monitor.paired ? name + ' · 本机 ICMP 测量结果' : '本机 ICMP 测量结果'">
            <h3 v-if="monitor.paired"><Monitor/>{{ name }}</h3>
            <p v-if="!result">等待本机 ICMP 结果。仅在满足授权、在线和频率限制时测量。</p>
            <template v-else>
              <div class="echo-metrics">
                <div><small>最近一次 · {{ result.last.at }}</small><strong>{{ result.last.value }}</strong></div>
                <div><small>探测丢包率</small><strong :class="{ 'has-timeouts': result.timeouts > 0 }">{{ result.loss }}</strong></div>
                <div><small>有效探测 {{ result.valid }} 次</small><span>回包 {{ result.received }}　超时 {{ result.timeouts }}</span></div>
                <div><small>未计入丢包</small><span>无法核实 {{ result.unavailable }}　取消 {{ result.canceled }}</span></div>
              </div>
              <ProbeTrend v-if="result.valid" :trend="result.trend"/>
              <details>
                <summary>
                  <span><ChevronRight/>本机明细 · 近 1 小时 {{ result.rows.length }} 次</span>
                  <span class="echo-sequence" aria-hidden="true">
                    <i v-for="(item, i) in result.rows" :key="i" :class="item.outcome" :title="item.at + ' · ' + item.value"></i>
                  </span>
                </summary>
                <p>本轮最多保留 12 条。探测丢包率按 ICMP 超时数除以有效探测数计算，业务丢包需另行判断。</p>
                <ol class="echo-rows" aria-label="从新到旧">
                  <li v-for="row in result.rows.slice().reverse()" :key="row.id">
                    <span>{{ row.at }}</span><span>{{ row.label }}</span><b>{{ row.outcome === 'received' ? row.value : '—' }}</b>
                  </li>
                </ol>
              </details>
            </template>
          </div>
        </template>
      </section>
      </template>
      <section v-else-if="section === 'files' && (controls?.files || controls?.drive)" class="tools" aria-label="文件与共享">
        <div v-if="controls.files" class="tool">
          <div><h3><Send/>Taildrop 文件传输</h3><p>在同一账号的个人设备之间发送文件。选择文件、核对设备和保存位置都在本机完成。</p></div>
          <div class="inline-actions">
            <button class="primary" :disabled="busy" @click="control('file-send')"><Send/>发送文件</button>
            <button :disabled="busy" @click="control('file-receive')"><Inbox/>接收文件</button>
          </div>
        </div>
        <div v-if="controls.drive" class="tool drive">
          <div>
            <h3><HardDrive/>Taildrive 目录共享 <span class="tag" :class="{ good: controls.sharing }">{{ controls.sharing ? '本窗口已启动 ' + controls.sharing + ' 项' : '本窗口未启动' }}</span></h3>
            <p>先核对网络的共享策略。每次选择一个本地目录和访问方式，默认只读。退出客户端会停止本窗口提供的访问，保留目录配置。</p>
          </div>
          <div class="inline-actions">
            <button :disabled="busy" @click="control('drive-list')"><HardDrive/>查看共享</button>
            <button :disabled="busy" @click="control('drive-share')"><FolderPlus/>新建共享</button>
            <button :disabled="busy" @click="control('drive-start')">启动已有共享</button>
            <button v-if="controls.sharing" :disabled="busy" @click="control('drive-stop')">停止本窗口共享</button>
            <button class="logout" :disabled="busy" @click="control('drive-unshare')">移除共享</button>
          </div>
        </div>
      </section>
      <section v-else-if="section === 'settings' && controls && (controls.logout || controls.switches.length)" class="preferences">
        <div class="card-head"><h3><SlidersHorizontal/>本机 VPN 设置</h3><span>需在 Windows 确认</span></div>
        <div v-for="item in controls.switches" :key="item.label" class="preference">
          <div><b>{{ item.label }}</b><p>{{ item.info }}</p></div>
          <button role="switch" :aria-checked="item.enabled" :aria-label="item.label" :disabled="busy"
            @click="control(item.action)"><span aria-hidden="true"/>{{ item.enabled ? '开启' : '关闭' }}</button>
        </div>
        <div v-if="controls.switches.length" class="preference">
          <div><b>使用出口节点</b>
            <p>{{ controls.usingExit ? '已配置。本机实际出口以网络状态为准。' : controls.advertising ? '本机已请求发布为出口节点，实际可用性取决于网络审批。' :
              controls.choose ? '在本机设备列表中选择在线出口。' : '当前没有可选择的在线出口。' }}</p>
          </div>
          <div class="inline-actions">
            <button v-if="controls.choose" :disabled="busy" @click="control('exit-choose')">选择出口</button>
            <button v-if="controls.clear" :disabled="busy" @click="control('exit-clear')">停止使用</button>
          </div>
        </div>
        <div v-if="controls.logout" class="preference">
          <div><b>当前账号</b><p>{{ controls.accounts ? '切换账号将停止本窗口的采集和共享。退出账号后需重新登录。' : '退出后再次连接需要重新登录。' }}</p></div>
          <div class="inline-actions">
            <button v-if="controls.accounts" :disabled="busy" @click="control('account-switch')"><UsersRound/>切换账号</button>
            <button class="logout" :disabled="busy" @click="control('logout')">退出账号</button>
          </div>
        </div>
      </section>
      <div v-else-if="section === 'diagnostics'" class="panels">
        <section v-if="updates" aria-labelledby="client-updates" class="release-panel">
          <div class="card-head">
            <h3 id="client-updates"><ArrowDownToLine/>客户端更新<span class="tag" :class="{ good: updates.open || updates.current }">{{ updates.label }}</span></h3>
            <div v-if="!updates.offline" class="inline-actions">
              <button v-if="updates.canCancel" :disabled="busy" @click="control('update-cancel')">取消操作</button>
              <button v-if="!updates.busy" :disabled="busy" @click="control('update-check')"><RefreshCw/>检查更新</button>
              <button v-if="updates.download" class="primary" :disabled="busy" @click="control('update-download')"><ArrowDownToLine/>下载并验签</button>
              <button v-if="updates.open" class="primary" :disabled="busy" @click="control('update-open')"><FileCheck2/>打开安装向导</button>
            </div>
          </div>
          <div class="release-info">
            <strong>本机 {{ view.desktop }}</strong>
            <span v-if="updates.channel">{{ updates.channel }}</span>
            <strong v-if="updates.latest">目标 {{ updates.latest }} · {{ updates.size }}</strong>
            <span v-if="updates.checked">上次核验 {{ updates.checked }}</span>
          </div>
          <div v-if="updates.percent != null" class="release-progress">
            <progress aria-label="下载进度" max="100" :value="updates.percent"/>{{ updates.percent }}%
          </div>
          <p role="status">{{ updates.info }}</p>
          <div v-if="!updates.offline" class="preference startup-setting">
            <p id="auto-check">桌面运行时每天检查一次，不自动下载安装。</p>
            <button role="switch" aria-label="每天检查更新" aria-describedby="auto-check" :aria-checked="updates.automatic"
              :disabled="busy || updates.busy" @click="control(updates.automatic ? 'update-off' : 'update-on')">
              <span aria-hidden="true"/>{{ updates.automatic ? '开启' : '关闭' }}
            </button>
          </div>
        </section>
        <div v-if="survey" class="diagnostic-tools" role="group" aria-label="单次测量工具">
          <button type="button" :disabled="busy" :aria-pressed="!relayTab" @click="relayTab = false; message = ''"><Activity/>对端体检</button>
          <button type="button" :disabled="busy" :aria-pressed="relayTab" @click="relayTab = true; message = ''"><Server/>私有中继测量</button>
        </div>
        <RelayCheck v-if="survey && relayTab" :panel="survey" :busy="busy" :checking="surveying" :canceling="canceling"
          :notice="surveyAction && (!survey.result || message !== responseText('survey-complete')) ? message : ''"
          @start="control" @cancel="cancelCheck"/>
        <PacketCheck v-else-if="packet" :panel="packet" :busy="busy" :checking="checking" :canceling="canceling"
          :notice="packetAction && (!packet.result || message !== responseText('packet-complete')) ? message : ''"
          @start="control" @cancel="cancelCheck"/>
        <CachedNetwork v-if="managed && data" :report="data" :links="links" :transport="transport" @connections="navigate('connections', 'events')"/>
        <section aria-labelledby="platform">
          <h3 id="platform"><Cpu/>运行环境</h3>
          <dl>
            <div><dt>操作系统</dt><dd>{{ view.system }}</dd></div>
            <div><dt>本机 / 程序架构</dt><dd>{{ view.native }} / {{ view.process }}</dd></div>
            <div><dt>系统服务</dt><dd><i :class="{ ok: data?.service.state === 'running' }"></i>{{ view.service }}</dd></div>
            <div><dt>服务启动方式</dt><dd>{{ view.startup }}</dd></div>
            <div><dt>服务来源</dt><dd>{{ view.placement }}</dd></div>
            <div><dt>核心报告版本</dt><dd>{{ view.core }}</dd></div>
          </dl>
        </section>
        <section aria-labelledby="trust">
          <h3 id="trust"><ShieldCheck/>完整性与授权</h3>
          <dl>
            <div><dt>Wintun 0.14.1</dt><dd>{{ view.digest }}</dd></div>
            <div><dt>Windows 签名</dt><dd :class="{ positive: view.signed }">{{ view.signature }}</dd></div>
            <div><dt>监控上报授权</dt><dd><CircleHelp v-if="!monitor || monitor.registration === '未核验'"/>{{ monitor?.registration || '未核验' }}</dd></div>
            <div><dt>桌面版本</dt><dd>{{ view.desktop }}</dd></div>
            <div><dt>服务端版本</dt><dd :title="monitor?.receipt ? '最近批次回执 · ' + monitor.receipt : undefined">{{ monitor?.server || '未确认' }}</dd></div>
            <div><dt>发行清单</dt><dd title="本页不对安装包进行验签"><FileCheck2/>本页未验签</dd></div>
            <div><dt>本机升级状态</dt><dd>{{ view.upgrade }}</dd></div>
          </dl>
        </section>
      </div>
      <HelpPage v-else-if="section === 'help'" :managed="managed" :tray="data?.tray === true" :unattended="controls?.unattended"/>
      <section v-else class="unavailable">
        <div class="signal"><Shield/><Info/></div>
        <h2>{{ title }}暂不可用</h2>
        <p v-if="error">未能读取本机状态，请刷新重试。</p>
        <p v-else-if="!data">正在读取本机状态。</p>
        <p v-else-if="!controls">请核对 Windows Full 的系统服务、驱动、登录状态和操作权限。核验通过前，桌面保持只读。</p>
        <p v-else-if="!view.connected">请先在本机概览中连接 VPN。</p>
        <p v-else>当前服务或账号未提供此功能。请核对本机版本和权限。</p>
        <button @click="navigate('diagnostics')"><Stethoscope/>查看本机诊断</button>
      </section>
    </div>
  </main>
</template>
