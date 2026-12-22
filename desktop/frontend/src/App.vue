<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { Activity, ArrowDownToLine, Check, ChevronRight, CircleAlert, CircleHelp, Cpu, FileCheck2, ArrowUpRight, Clock3, Info, LayoutDashboard, PanelBottomClose, Power, Radio, Shield, Stethoscope,
  Fingerprint, KeyRound, LoaderCircle, Monitor, Network, RefreshCw, Server, ShieldCheck, SlidersHorizontal, Unplug } from '@lucide/vue'
import { controlView, monitorView, responseText, summarize, type LocalAction, type MonitorAction, type Report } from './model'
import observerLogo from '../../../web/public/observer.svg?no-inline'

const data = shallowRef<Report>()
const error = ref(false)
const loading = ref(false)
const view = computed(() => summarize(data.value))
const controls = computed(() => controlView(data.value))
const monitor = computed(() => monitorView(data.value))
// Only verified control of a running managed service permits this advice.
const managed = computed(() => !!controls.value && view.value.connected)
const section = ref('overview')
const pending = ref<LocalAction | MonitorAction>()
const message = ref('')
const busy = computed(() => loading.value || !!pending.value)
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
  const node = page === 'settings' ? settings.value : page === 'diagnostics' ? diagnostics.value : page === 'monitor' ? collection.value : undefined
  if (node) {
    if (node instanceof HTMLDetailsElement) node.open = true
    node.scrollIntoView({ block: 'start' })
    node.focus({ preventScroll: true })
  } else {
    section.value = 'overview'
    window.scrollTo(0, 0)
    if (page === 'settings' || page === 'monitor') message.value = '请先核对本机 Full 服务、驱动与登录状态。'
  }
}
function trayRequest(action: unknown) {
  if (!current || typeof action !== 'string' || pending.value ||
      !['overview', 'settings', 'monitor', 'diagnostics', 'devices', 'connect', 'disconnect', 'login', 'logout', 'exit-choose', 'exit-clear'].includes(action)) return
  requested = action
  if (!document.hidden && !loading.value) void inspect()
}
async function dispatchTray() {
  const action = requested
  requested = ''
  await nextTick()
  if (document.hidden || !current || busy.value) return
  if (['overview', 'settings', 'monitor', 'diagnostics'].includes(action)) return navigate(action)
  // A command must still be available on the new view. Never turn a stale
  // "connect" into "disconnect", even if the connection changed meanwhile.
  if (!document.hasFocus() || !controls.value || !data.value?.controls?.actions.includes(action)) {
    message.value = '当前状态已变化或窗口未激活，请在窗口中复核后再操作。'
    return
  }
  if (action.startsWith('exit-') || action === 'logout') navigate('settings')
  await control(action as LocalAction)
}
async function inspect(feedback = '') {
  if (!current || document.hidden || busy.value) return
  clearTimeout(followUp)
  const started = generation
  message.value = feedback
  loading.value = true
  try {
    const api = window.go?.main?.Desktop
    if (!api) throw new Error()
    const result = await api.Inspect()
    if (!current || document.hidden || started !== generation) return
    if (!result?.network || !result.service || !result.platform || !Number.isFinite(Date.parse(result.at))) throw new Error()
    data.value = result
    error.value = false
  } catch {
    if (!current || document.hidden || started !== generation) return
    data.value = undefined
    error.value = true
  } finally {
    loading.value = false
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
          followUp = window.setTimeout(() => void inspect(), 2000)
        }
      } else if ((data.value?.setup && !monitor.value) || data.value?.monitor?.state === 'waiting') {
        quickChecks = 0
        followUp = window.setTimeout(() => void inspect(), 5000)
      } else quickChecks = 0
    }
  }
}
async function control(action: LocalAction | MonitorAction) {
  const c = action.startsWith('monitor-') ? monitor.value : controls.value
  const api = window.go?.main?.Desktop
  if (!current || document.hidden || busy.value || !c?.revision || !api) return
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
  refresh = window.setInterval(() => { if (!document.hidden) void inspect() }, 30000)
  document.addEventListener('visibilitychange', wake)
})
onBeforeUnmount(() => {
  current = false
  offTray?.()
  clearTimeout(followUp)
  clearInterval(refresh)
  document.removeEventListener('visibilitychange', wake)
})
const pathLabels = ['IPv4 直连', 'IPv6 直连', '设备中继', '路径未确认']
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
    ...(v.paths ? pathLabels.map((label, i) => label + '　' + v.paths![i]) : ['活跃链路　未核验']),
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
  <aside class="rail">
    <div class="brand">
      <img :src="observerLogo" width="38" height="38" alt="" />
      <div>Tailnet <span>Observer</span><small>Windows Full</small></div>
    </div>
    <nav aria-label="本机功能">
      <button :aria-current="section === 'overview' ? 'page' : undefined" @click="navigate('overview')"><LayoutDashboard/>本机概览</button>
      <button v-if="controls?.devices" :disabled="busy" @click="control('devices')"><Network/>网络设备<ArrowUpRight class="open-icon"/></button>
      <button v-if="monitor" :aria-current="section === 'monitor' ? 'page' : undefined" @click="navigate('monitor')"><Radio/>监控采集</button>
      <button v-if="controls && (controls.logout || controls.switches.length)" :aria-current="section === 'settings' ? 'page' : undefined" @click="navigate('settings')"><SlidersHorizontal/>VPN 设置</button>
      <button :aria-current="section === 'diagnostics' ? 'page' : undefined" @click="navigate('diagnostics')"><Stethoscope/>诊断与版本</button>
    </nav>
    <div class="rail-foot">
      <div class="local">
        <div><Monitor/>本机 · {{ view.native }}</div>
        <p>{{ controls ? '本机控制' : '只读检查' }} · 每 30 秒刷新</p>
      </div>
      <button @click="exportReport" :disabled="!data || busy" title="不包含设备名称、IP、凭据或原始日志"><ArrowDownToLine/>导出脱敏摘要</button>
    </div>
  </aside>
  <main>
    <header>
      <h1>本机概览</h1>
      <div class="actions">
        <span>更新于 {{ checked }}</span>
        <button @click="inspect()" :disabled="busy"><RefreshCw :class="{ spin: loading }"/>{{ loading ? '检查中' : '刷新' }}</button>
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
    <p v-if="pending || message" class="notice" role="status" aria-live="polite">
      <LoaderCircle v-if="pending" class="spin"/><Info v-else/>
      {{ pending === 'devices' ? '请在网络设备窗口查看和搜索。' : pending ? '请在 Windows 本机确认操作。' : message }}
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
        <p v-else-if="monitor.canProbe">当前为被动采集。可选一个在线设备测量延迟和探测丢包率。</p>
        <p v-if="monitor.probing">本轮已选择低频 ICMP 测量。回显结果可在服务端链路详情查看。</p>
      </div>
      <div class="inline-actions">
        <button v-if="monitor.configure" class="primary" :disabled="busy" @click="control('monitor-configure')"><Server/>配置监控</button>
        <button v-if="monitor.compare" class="primary" :disabled="busy" @click="control('monitor-compare')"><Fingerprint/>核对申请</button>
        <button v-if="monitor.canProbe" class="primary" :disabled="busy" @click="control('monitor-probe')"><Activity/>选择测量对端</button>
        <button v-if="monitor.canPassive" :disabled="busy" @click="control('monitor-passive')">恢复被动采集</button>
        <button v-if="monitor.action && monitor.label" :disabled="busy" @click="control(monitor.action)">{{ monitor.label }}</button>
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
    <section v-if="managed" class="tray-info">
      <PanelBottomClose/>
      <div><h3>关闭窗口与退出</h3>
        <p>{{ data?.tray === true ? '托盘已就绪。点 × 隐藏窗口，采集继续。' : '暂未检测到托盘。请保留窗口，以免采集中断。' }}退出 Observer 会停止本次采集，VPN 由系统服务维持。</p>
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
            controls.choose ? '通过本机系统菜单选择在线设备。' : '当前没有可选择的在线出口。' }}</p>
        </div>
        <div class="inline-actions">
          <button v-if="controls.choose" :disabled="busy" @click="control('exit-choose')">选择出口</button>
          <button v-if="controls.clear" :disabled="busy" @click="control('exit-clear')">停止使用</button>
        </div>
      </div>
      <div v-if="controls.logout" class="preference">
        <div><b>当前账号</b><p>退出后再次连接需要重新登录。</p></div>
        <button class="logout" :disabled="busy" @click="control('logout')">退出账号</button>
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
      <p>活跃链路按本次状态中可确认的端点分类，排除密钥已过期的设备。只有首选 DERP 区域或端点信息冲突时，路径未确认。数量不代表历史连接时长或流量。</p>
      <p>启动方式来自 Windows 服务配置。自动启动不代表账号已开启无人值守，注销或重启后能否继续连接需另行验证。</p>
      <p>核心版本由本机服务报告。升级状态只反映本机条件，未联网查询新版本。如需更新桌面组件，请用已验签的完整安装包检查。</p>
      <p>只校验程序目录中的驱动文件。缓存签名检查不代表驱动已加载。上报权限和实际到达时间请在私网 Observer 看板确认。</p>
      <p v-if="!controls">请核对 Windows Full 的系统服务、驱动、登录状态和操作权限。核验通过前，桌面保持只读。</p>
      <p v-if="monitor">监控采集只跟踪本窗口启动的任务。隐藏到托盘后继续采集，退出程序时结束本轮采集。上报授权显示本轮最后一次核实的状态，回执时间按本机收到确认的时间显示。</p>
      <p>托盘可用时关闭窗口会隐藏到托盘，采集继续运行。右键点击 Tailnet Observer 图标可检查连接、配置监控或退出桌面程序。退出将停止本窗口的采集，系统 VPN 继续运行。</p>
    </details>
  </main>
</template>
