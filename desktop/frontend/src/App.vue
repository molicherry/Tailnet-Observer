<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { PanelLeftClose, PanelLeftOpen, FolderOpen, Send, Inbox, FolderPlus, UsersRound, HardDrive, X, Activity, ArrowDownToLine, Check, ChevronRight, CircleAlert, CircleHelp, Cpu, FileCheck2, ArrowUpRight, Clock3, Info, LayoutDashboard, PanelBottomClose, Power, Radio, Shield, Stethoscope,
  Fingerprint, KeyRound, LoaderCircle, Monitor, Network, RefreshCw, Server, ShieldCheck, SlidersHorizontal, Unplug } from '@lucide/vue'
import { controlView, monitorView, responseText, summarize, type LocalAction, type MonitorAction, type Report } from './model'
import ConnectionPanel from './ConnectionPanel.vue'
import { connectionView, echoView } from './links'
import observerLogo from '../../../web/public/observer.svg?no-inline'

const data = shallowRef<Report>()
const error = ref(false)
const loading = ref(false)
const view = computed(() => summarize(data.value))
const controls = computed(() => controlView(data.value))
const monitor = computed(() => monitorView(data.value))
const echo = computed(() => monitor.value?.canPassive ? echoView(data.value) : undefined)
// Only verified control of a running managed service permits this advice.
const managed = computed(() => !!controls.value && view.value.connected)
const links = computed(() => connectionView(data.value, managed.value))
const section = ref('overview')
const compact = window.matchMedia('(max-width: 890px)')
const folded = ref(compact.matches)
const followWidth = () => { folded.value = compact.matches }
const pageList = computed(() => [
  { key: 'overview', title: '本机概览', icon: LayoutDashboard, show: true },
  { key: 'connections', title: '对端连接', icon: Network, show: !!links.value },
  { key: 'devices', title: '网络设备', icon: Monitor, show: controls.value?.devices },
  { key: 'monitor', title: '监控采集', icon: Radio, show: !!monitor.value },
  { key: 'files', title: '文件与共享', icon: FolderOpen, show: controls.value?.drive || controls.value?.files },
  { key: 'settings', title: 'VPN 设置', icon: SlidersHorizontal, show: controls.value && (controls.value.logout || controls.value.switches.length > 0) },
  { key: 'diagnostics', title: '诊断与版本', icon: Stethoscope, show: true },
].filter(item => item.show))
const connections = ref<HTMLElement>()
const files = ref<HTMLElement>()
const pending = ref<LocalAction | MonitorAction>()
const message = ref('')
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
const settings = ref<HTMLDetailsElement>()
const diagnostics = ref<HTMLElement>()
const collection = ref<HTMLElement>()
function navigate(page: string) {
  section.value = page
  const node = page === 'connections' ? connections.value : page === 'files' ? files.value : page === 'settings' ? settings.value : page === 'diagnostics' ? diagnostics.value : page === 'monitor' ? collection.value : undefined
  if (node) {
    if (node instanceof HTMLDetailsElement) node.open = true
    node.scrollIntoView({ block: 'start' })
    node.focus({ preventScroll: true })
  } else {
    section.value = 'overview'
    window.scrollTo(0, 0)
    if (page !== 'overview') message.value = '请先核对本机 Full 服务、驱动与登录状态。'
  }
}
function trayRequest(action: unknown) {
  if (!current || typeof action !== 'string' || pending.value ||
      !['overview', 'connections', 'files', 'settings', 'monitor', 'diagnostics', 'devices', 'connect', 'disconnect', 'login', 'logout', 'account-switch', 'exit-choose', 'exit-clear'].includes(action)) return
  requested = action
  if (!document.hidden && !loading.value) void inspect()
}
async function dispatchTray() {
  const action = requested
  requested = ''
  await nextTick()
  if (document.hidden || !current || busy.value) return
  if (['overview', 'connections', 'files', 'settings', 'monitor', 'diagnostics'].includes(action)) return navigate(action)
  // A command must still be available on the new view. Never turn a stale
  // "connect" into "disconnect", even if the connection changed meanwhile.
  if (!document.hasFocus() || !controls.value || !data.value?.controls?.actions.includes(action)) {
    message.value = '当前状态已变化或窗口未激活，请在窗口中复核后再操作。'
    return
  }
  if (action.startsWith('exit-') || action === 'logout') navigate('settings')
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
        // Only the native window can submit a server address. Opening it
        // once cannot enroll the machine or approve a collector.
        offeredSetup = true
        void nextTick(() => navigate('monitor'))
        void control('monitor-configure')
      }
      else if (monitor.value && ['starting', 'stopping'].includes(data.value?.monitor?.state ?? '')) {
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
async function control(action: LocalAction | MonitorAction) {
  const c = action.startsWith('monitor-') ? monitor.value : controls.value
  const api = window.go?.main?.Desktop
  if (!current || document.hidden || busy.value || !c?.revision || !api) return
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
  message.value = ''
  let result: unknown
  try {
    result = await api.Control(action, c.revision)
  } catch {
    result = 'unconfirmed'
  } finally {
    pending.value = undefined
    if (current && !document.hidden) {
      await inspect(started === generation ? responseText(result) : '')
    }
  }
}

function wake() {
  if (!document.hidden) void inspect()
  else {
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
  current = false
  offTray?.()
  compact.removeEventListener('change', followWidth)
  clearTimeout(followUp)
  clearInterval(refresh)
  document.removeEventListener('visibilitychange', wake)
})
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
    ...(monitor.value ? ['本窗口采集　' + monitor.value.status, '最近批次回执　' + (monitor.value.receipt || '未确认')] : []),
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
      <div>Tailnet <span>Observer</span><small>Windows Full</small></div>
    </div>
    <nav aria-label="本机功能">
      <button v-for="item in pageList" :key="item.key" :title="item.title" :aria-label="item.title"
        :disabled="item.key === 'devices' && busy" :aria-current="section === item.key ? 'page' : undefined"
        @click="item.key === 'devices' ? control('devices') : navigate(item.key)">
        <component :is="item.icon"/><span>{{ item.title }}</span><ArrowUpRight v-if="item.key === 'devices'" class="open-icon"/>
      </button>
    </nav>
    <div class="rail-foot">
      <div class="local">
        <div><Monitor/>本机 · {{ view.native }}</div>
        <p>{{ controls ? '本机控制' : '只读检查' }} · 每 30 秒更新</p>
      </div>
      <button v-if="controls?.accounts" @click="control('account-switch')" :disabled="busy" title="切换账号" aria-label="切换账号">
        <UsersRound/><span>切换账号</span>
      </button>
      <button @click="exportReport" :disabled="!data || busy" aria-label="导出脱敏摘要" title="导出脱敏摘要，不含设备名称、地址或凭据">
        <ArrowDownToLine/><span>导出脱敏摘要</span>
      </button>
    </div>
  </aside>
  <main :class="{ wide: folded }">
    <header>
      <div class="headline">
        <button class="collapse" aria-controls="sidebar" :aria-expanded="!folded" :title="folded ? '展开侧边栏' : '折叠侧边栏'"
          :aria-label="folded ? '展开侧边栏' : '折叠侧边栏'" @click="folded = !folded">
          <PanelLeftOpen v-if="folded"/><PanelLeftClose v-else/>
        </button>
        <h1>本机概览</h1>
      </div>
      <div class="actions">
        <span title="每 30 秒自动更新">更新于 {{ checked }}</span>
        <button @click="inspect()" :disabled="busy"><RefreshCw :class="{ spin: loading && !background }"/>刷新</button>
      </div>
    </header>
    <section class="network" :class="{ online: view.connected, failed: error }" aria-label="本机连接">
      <div class="connection">
        <div class="status" aria-live="polite">
          <div class="signal">
            <Shield aria-hidden="true"/>
            <component :is="error ? CircleAlert : loading && !data ? LoaderCircle : view.connected ? Check : Unplug" :class="{ spin: loading && !data }"/>
          </div>
          <div>
            <p class="service-label"><i/>{{ controls ? 'Windows Full' : 'Tailscale' }} · VPN</p>
            <h2>{{ error ? '检查不可用' : loading && !data ? '正在检查' : view.network }}</h2>
          </div>
        </div>
        <button v-if="controls" class="primary" :class="{ secondary: controls.primary.action === 'disconnect' }"
          @click="control(controls.primary.action)" :disabled="busy">
          <LoaderCircle v-if="pending === controls.primary.action" class="spin"/><Power v-else/>
          {{ controls.primary.label }}
        </button>
      </div>
      <p class="hint">{{ error ? '无法读取本机状态。请在桌面客户端中刷新。' : !data ? '正在读取 Windows 服务和本地状态。' :
          managed ? 'Windows Full 正在管理 VPN。可以在官方托盘菜单选 Exit，请保留系统服务。' : view.detail }}</p>
      <div class="metrics">
        <div v-for="(m, i) in metrics" :key="m.name" :title="m.tip" :class="{ warn: i === 2 && (view.counts[i] ?? 0) > 0 }">
          <span><component :is="m.icon"/>{{ m.name }}</span>
          <strong>{{ view.counts[i] ?? '—' }}</strong>
        </div>
      </div>
    </section>
    <section v-if="view.connected" class="paths" aria-label="当前活跃链路">
      <h3><Activity/>当前活跃链路</h3>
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
    <section v-if="links && data" ref="connections" tabindex="-1" class="connections" aria-label="本机对端连接">
      <ConnectionPanel :links="links" :at="data.at"/>
    </section>
    <p v-if="pending || message" class="notice toast" role="status" aria-live="polite">
      <LoaderCircle v-if="pending" class="spin"/><Info v-else/>
      {{ pending === 'devices' ? '请在网络设备窗口查看和搜索。' : pending ? '请在 Windows 本机确认操作。' : message }}
      <button v-if="!pending" aria-label="关闭提示" @click="message = ''"><X/></button>
    </p>
    <p v-if="data?.setup && !monitor" class="notice" role="status">安装向导 · 配置监控<br>
      {{ view.connected ? '等待核实 Full 服务和当前登录用户。' : '请先登录并连接 Tailscale。连接成功后将打开服务器地址窗口。' }}
    </p>
    <section v-if="monitor" ref="collection" tabindex="-1" class="monitor" aria-label="本窗口监控采集">
      <div aria-live="polite">
        <h3><Radio/>监控采集<span class="tag" :class="{ good: monitor.approved, waiting: monitor.waiting }">{{ monitor.status }}</span></h3>
        <p>{{ monitor.info }}</p>
        <p class="receipt"><Clock3/>最近批次回执　{{ monitor.receipt || '未确认' }}</p>
        <p v-if="monitor.excluded">不能测量本机或监控接收端。仍在被动采集，请选择其他在线设备。</p>
        <p v-else-if="monitor.canProbe">被动采集中。选择一台在线设备可加测延迟和探测丢包率。</p>
        <p v-if="monitor.probing">正在低频测量{{ links?.measuring ? ' ' + links.measuring : '所选设备' }}。{{ echo ? '服务端链路详情可查看已送达的记录。' : '等待本机 ICMP 结果。仅在满足授权、在线和频率限制时测量。' }}</p>
      </div>
      <div class="inline-actions">
        <button v-if="monitor.configure" class="primary" :disabled="busy" @click="control('monitor-configure')"><Server/>配置监控</button>
        <button v-if="monitor.compare" class="primary" :disabled="busy" @click="control('monitor-compare')"><Fingerprint/>核对申请</button>
        <button v-if="monitor.canProbe" class="primary" :disabled="busy" @click="control('monitor-probe')"><Activity/>选择测量对端</button>
        <button v-if="monitor.canPassive" :disabled="busy" @click="control('monitor-passive')">恢复被动采集</button>
        <button v-if="monitor.action && monitor.label" :disabled="busy" @click="control(monitor.action)">{{ monitor.label }}</button>
      </div>
      <div v-if="echo" class="echo" role="region" aria-label="本机 ICMP 测量结果">
        <div class="echo-metrics">
          <div><small>最近一次 · {{ echo.last.at }}</small><strong>{{ echo.last.value }}</strong></div>
          <div><small>探测丢包率</small><strong>{{ echo.loss }}</strong></div>
          <div><small>有效探测 {{ echo.valid }} 次</small><span>回包 {{ echo.received }}　超时 {{ echo.timeouts }}</span></div>
          <div><small>未计入丢包</small><span>无法核实 {{ echo.unavailable }}　取消 {{ echo.canceled }}</span></div>
        </div>
        <details>
          <summary>
            <span><ChevronRight/>本机明细 · 近 1 小时 {{ echo.rows.length }} 次</span>
            <span class="echo-sequence" aria-hidden="true">
              <i v-for="(item, i) in echo.rows" :key="i" :class="item.outcome" :title="item.at + ' · ' + item.value"></i>
            </span>
          </summary>
          <p>本轮最多保留 12 条。探测丢包率按 ICMP 超时数除以有效探测数计算，业务丢包需另行判断。</p>
          <ol class="echo-rows" aria-label="从新到旧">
            <li v-for="row in echo.rows.slice().reverse()" :key="row.id">
              <span>{{ row.at }}</span><span>{{ row.label }}</span><b>{{ row.outcome === 'received' ? row.value : '—' }}</b>
            </li>
          </ol>
        </details>
      </div>
    </section>
    <section v-if="controls?.files || controls?.drive" ref="files" tabindex="-1" class="tools" aria-label="文件与共享">
      <h3><FolderOpen/>文件与共享</h3>
      <div v-if="controls.files" class="tool">
        <div><h4>Taildrop 文件传输</h4><p>在同一账号的个人设备之间发送文件。选择文件、核对设备和保存位置都在本机完成。</p></div>
        <div class="inline-actions">
          <button class="primary" :disabled="busy" @click="control('file-send')"><Send/>发送文件</button>
          <button :disabled="busy" @click="control('file-receive')"><Inbox/>接收文件</button>
        </div>
      </div>
      <div v-if="controls.drive" class="tool drive">
        <div>
          <h4>Taildrive 目录共享 <span class="tag" :class="{ good: controls.sharing }">{{ controls.sharing ? '本窗口已启动 ' + controls.sharing + ' 项' : '本窗口未启动' }}</span></h4>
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
    <section v-if="managed" class="tray-info">
      <PanelBottomClose/>
      <div><h3>关闭窗口与退出</h3>
        <p>{{ data?.tray === true ? '托盘已就绪。点 × 隐藏窗口，采集和已启动的共享继续。' : '暂未检测到托盘。请保留窗口，以免采集中断。' }}退出 Observer 会停止本窗口的采集和共享，VPN 由系统服务维持。</p>
        <p>{{ controls?.unattended ? '无人值守已开启，注销 Windows 后服务仍可保持连接。' : '无人值守未开启，注销 Windows 后 VPN 可能断开。' }}</p>
        <p>想在登录 Windows 时只启动 Observer？在完整安装向导里打开客户端，按提示接管托盘启动项。请保留原版程序以备恢复。</p>
      </div>
    </section>
    <details v-if="controls && (controls.logout || controls.switches.length)" ref="settings" tabindex="-1" class="preferences">
      <summary><ChevronRight/><SlidersHorizontal/>本机 VPN 设置<span>需在 Windows 确认</span></summary>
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
          <button v-if="controls.accounts" :disabled="busy" @click="control('account-switch')"><UsersRound/>切换 Tailscale 账号</button>
          <button class="logout" :disabled="busy" @click="control('logout')">退出账号</button>
        </div>
      </div>
    </details>
    <div ref="diagnostics" class="panels" tabindex="-1">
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
          <div><dt>发行清单</dt><dd><FileCheck2/>未验证签名</dd></div>
          <div><dt>本机升级状态</dt><dd>{{ view.upgrade }}</dd></div>
        </dl>
      </section>
    </div>
    <details>
      <summary><ChevronRight/><Fingerprint/>如何判读检查结果</summary>
      <p>服务运行与 VPN 连接分别检查。可见和活跃数量来自本机状态，未确认的数值显示为横线。失联或过期不会被当作零延迟或离线。</p>
      <p>活跃链路按本机核心报告或明确的端点分类，排除密钥已过期的设备。只看到首选 DERP 区域时，路径仍未确认。数量不代表历史连接时长或流量。</p>
      <p>启动方式来自 Windows 服务配置。自动启动不代表账号已开启无人值守，注销或重启后能否继续连接需另行验证。</p>
      <p>核心版本由本机服务报告。升级状态只反映本机条件，未联网查询新版本。如需更新桌面组件，请用已验签的完整安装包检查。</p>
      <p>只校验程序目录中的驱动文件。缓存签名检查不代表驱动已加载。上报权限和实际到达时间请在私网 Observer 看板确认。</p>
      <p v-if="!controls">请核对 Windows Full 的系统服务、驱动、登录状态和操作权限。核验通过前，桌面保持只读。</p>
      <p v-if="monitor">监控采集只跟踪本窗口启动的任务。隐藏到托盘后继续采集，退出程序时结束本轮采集。上报授权显示本轮最后一次核实的状态，回执时间按本机收到确认的时间显示。</p>
      <p>托盘可用时关闭窗口会隐藏到托盘，采集继续运行。右键点击 Tailnet Observer 图标可检查连接、配置监控或退出桌面程序。退出将停止本窗口的采集，系统 VPN 继续运行。</p>
    </details>
  </main>
</template>
