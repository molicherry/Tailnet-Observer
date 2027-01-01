<script setup lang="ts">
import { ui } from './locale'
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { AlertTriangle, ArrowLeft, ChevronRight, CircleHelp, Laptop, LayoutDashboard, LogOut, Monitor, Network, Radio, RefreshCw, Server, ShieldCheck, Waypoints, WifiOff, X } from '@lucide/vue'
import { ApiError, request, sourceRoute, type Decision, type Session } from './api'
import { modeName, project, sourceState, timeText, type Snapshot, type Source } from './model'
import SignIn from './SignIn.vue'
import Overview from './Overview.vue'
import Nodes from './Nodes.vue'
import Links from './Links.vue'
import NetworkView from './Network.vue'
import { networkURL, type NetworkSnapshot } from './network'
import NodeDetail from './NodeDetail.vue'
import Collectors from './Collectors.vue'
import { replacementFor, type Replacement } from './collectors'
import { enrollmentID, sourceID, topologyRoute } from './source'
import Diagnostics from './Diagnostics.vue'
import ActivityView from './ActivityView.vue'
import AlertCenter from './AlertCenter.vue'
import type { AlertView } from './alerts'
import { Bell, ListFilter, Settings2, Stethoscope } from '@lucide/vue'
import Preferences from './Preferences.vue'
import PrivateRelays from './PrivateRelays.vue'
import type { Relays } from './derp'
import NetworkPreview from './NetworkPreview.vue'
import { display } from './preferences'

const secure = location.protocol === 'https:'
const session = shallowRef<Session | null>(null)
const snapshot = shallowRef<Snapshot | null>(null)
const graph = shallowRef<NetworkSnapshot | null>(null)
const alertData = shallowRef<AlertView | null>(null)
const relays = shallowRef<Relays | null>(null)
const relayAt = ref(0)
const selected = ref('')
const deciding = ref(false)
const decisionMessage = ref('')
const sourceNotice = ref('')
let pendingRead: AbortController | undefined
const authBusy = ref(false)
const pendingLogout = ref('')
const remaining = ref(0)
const loading = ref(false)
const auto = ref(true)
const authError = ref('')
const fetchError = ref('')
const help = ref<HTMLDialogElement>()
const hash = ref(window.location.hash)
const route = computed(() => /^#(nodes|links|matrix|collectors|diagnostics)(?:\/(.*))?$/.exec(hash.value))
const readOnly = computed(() => session.value?.read_only === true)
const admin = computed(() => !readOnly.value && !session.value?.viewer)
const alertPage = computed(() => admin.value && hash.value === '#alerts')
const relayPage = computed(() => admin.value && hash.value === '#derp')
const settings = computed(() => !readOnly.value && hash.value === '#settings')
const networkRoute = computed(() => readOnly.value ? null : topologyRoute(hash.value))
const networkNode = computed(() => networkRoute.value?.node ?? '')
const eventsPage = computed(() => !readOnly.value && hash.value === '#events')
const section = computed(() => alertPage.value ? 'alerts' : relayPage.value ? 'derp' : settings.value ? 'settings' : eventsPage.value ? 'events' : !readOnly.value && hash.value === '#source' ? 'source' : networkRoute.value ? 'topology' : !admin.value && route.value?.[1] === 'collectors' ? 'overview' : route.value?.[1] || 'overview')
const page = computed(() => (route.value?.[2] !== undefined && section.value !== 'overview') || networkRoute.value?.peer ? 'detail' : section.value)
const current = computed(() => networkRoute.value?.peer || route.value?.[2] || '')
const linkView = computed(() => ['links', 'matrix', 'topology'].includes(section.value))
const networkPage = computed(() => eventsPage.value || page.value === 'topology' || !!networkNode.value)
const home = computed(() => !readOnly.value && page.value === 'overview')
const updated = computed(() => alertPage.value ? (alertData.value?.now ? new Date(alertData.value.now).toISOString() : undefined) : relayPage.value ? (relayAt.value ? new Date(relayAt.value).toISOString() : undefined) : networkPage.value ? graph.value?.server_time
  : home.value ? snapshot.value?.overview?.server_time || snapshot.value?.server_time : snapshot.value?.server_time)
const title = computed(() => alertPage.value ? ui('告警中心') : relayPage.value ? ui('私有中继') : page.value === 'detail' ? (linkView.value && !networkNode.value && current.value !== snapshot.value?.collector?.node_id ? ui('链路详情') : ui('节点详情'))
  : eventsPage.value ? ui('事件中心') : page.value === 'source' ? ui('单机概览') : networkPage.value ? ui('全网拓扑') : linkView.value ? ui('链路视图') : page.value === 'nodes' ? ui('节点列表') : page.value === 'collectors' ? ui('采集器')
    : page.value === 'diagnostics' ? ui('基础诊断') : settings.value ? ui('设置') : ui('网络概览'))
const signedIn = computed(() => session.value?.state === 'authenticated')
const now = ref(Date.now())
const localClock = ref(Date.now())
const fullDiagnosis = computed(() => !readOnly.value && page.value === 'diagnostics' && /^fc-[a-f0-9]{32}$/.test(selected.value))
const view = computed(() => snapshot.value && project(snapshot.value, now.value))
const sources = computed(() => snapshot.value?.roster?.sources ?? [])
const activeSource = computed(() => sources.value.find(s => s.agent_id === selected.value))
let localAt = 0
let monotonicAt = 0
let expires = 0
let nextCheck = 0
let epoch = 0
let timer: number
watch(() => display.refresh, seconds => { nextCheck = Date.now() + seconds * 1000 })
watch(title, value => { if (signedIn.value) document.title = value + ' · Tailnet Observer' })

function routeChanged() {
  const previous = networkPage.value
  const wasEvents = eventsPage.value
  const wasAlert = alertPage.value
  const wasRelay = relayPage.value
  const wasHome = home.value
  const wasDiagnosing = fullDiagnosis.value
  hash.value = window.location.hash
  if (page.value !== 'collectors') decisionMessage.value = ''
  if (wasAlert && !alertPage.value) alertData.value = null
  const next = networkRoute.value?.agent || selected.value
  // A private response can contain both the local view and the independent
  // all-writer graph. Switch projections without another network read.
  if (signedIn.value && (previous !== networkPage.value || wasAlert !== alertPage.value || wasRelay !== relayPage.value || wasEvents !== eventsPage.value ||
    (fullDiagnosis.value && !wasDiagnosing) || next !== selected.value)) changeSource(next)
  else if (signedIn.value && home.value && !wasHome && !snapshot.value?.overview && !loading.value) void refresh()
  if (home.value) sourceNotice.value = ''
  window.scrollTo(0, 0)
  document.title = title.value + ' · Tailnet Observer'
  document.getElementById('page-title')?.focus({ preventScroll: true })
}

function clearSession() {
  epoch++
  pendingRead?.abort()
  selected.value = ''
  sourceNotice.value = ''
  decisionMessage.value = ''
  deciding.value = false
  session.value = null
  alertData.value = null
  relays.value = null
  relayAt.value = 0
  snapshot.value = null
  graph.value = null
  fetchError.value = ''
  loading.value = false
  help.value?.close()
  document.title = 'Tailnet Observer'
}

function sessionRejected() {
  if (!signedIn.value) return
  clearSession()
  void checkSession()
}

function accept(s: Session) {
  if (s.read_only && (!secure || (s.state !== 'login' && s.state !== 'authenticated'))) {
    clearSession()
    authError.value = ui('只读入口需要 HTTPS 和预先设置的独立账号。')
    return
  }
  session.value = s
  remaining.value = s.expires_in
  expires = Date.now() + s.expires_in * 1000
  nextCheck = Date.now() + 5000
  if (signedIn.value) {
    routeChanged()
    void refresh()
  }
}

async function checkSession() {
  if (authBusy.value) return
  if (pendingLogout.value) return signOut()
  authBusy.value = true
  authError.value = ''
  try {
    accept(await request<Session>('session'))
  } catch (err) {
    authError.value = err instanceof ApiError && err.status === 429 ? ui('请求过于频繁，请稍后再试。') : ui('连接失败，请检查访问地址和设备权限。')
    nextCheck = Date.now() + 30000
  } finally {
    authBusy.value = false
  }
}

async function signIn(username: string, password: string) {
  const s = session.value
  if (!s || authBusy.value || (s.state !== 'login' && s.state !== 'setup')) return
  authBusy.value = true
  authError.value = ''
  try {
    accept(await request<Session>(s.state, s.csrf, { username, password }))
  } catch (err) {
    const code = err instanceof ApiError ? err.status : 0
    let message = ui('无法完成登录，请检查私网连接。')
    if (code === 400) message = ui('用户名或密码格式不符合要求。')
    if (code === 401) message = ui('用户名、密码有误或会话已过期。')
    if (code === 429) message = ui('尝试次数过多，请等待一分钟后重试。')
    if (code === 403 || code === 409 || code === 401 && s.state === 'setup') {
      authBusy.value = false
      await checkSession()
      message = ui('浏览器授权已变化，请确认当前状态。')
    }
    authError.value = message
  } finally {
    authBusy.value = false
  }
}

async function signOut(): Promise<void> {
  pendingLogout.value = session.value?.csrf || pendingLogout.value
  clearSession()
  authBusy.value = true
  try {
    await request('logout', pendingLogout.value, {})
  } catch (error) {
    if (!(error instanceof ApiError && error.status === 401)) {
      authError.value = ui('未能确认服务器注销。请重试退出或清除此站点 Cookie。')
      return
    }
  } finally {
    authBusy.value = false
  }
  pendingLogout.value = ''
  location.hash = ''
  await checkSession()
}

function updateTime() {
  if (updated.value) {
    const elapsed = Math.max(0, Date.now() - localAt, performance.now() - monotonicAt)
    now.value = Date.parse(updated.value) + elapsed
  }
}

function switchSource(source: Source, peer?: string) {
  if (deciding.value || !signedIn.value) return
  sourceNotice.value = ''
  if (networkRoute.value && peer) {
    location.hash = networkURL(source, peer)
    return
  }
  if (peer) location.hash = '#' + section.value + '/' + encodeURIComponent(peer)
  else if (page.value === 'detail') location.hash = '#' + section.value
  else if (page.value === 'collectors') location.hash = '#source'
  const agent = source.agent_id
  if (selected.value === agent) return
  changeSource(agent)
}

function changeSource(id: string) {
  // A decision already invalidated all reads. Let it finish and refresh
  // the new page even if the user navigates while the write is in flight.
  if (!deciding.value) epoch++
  pendingRead?.abort()
  loading.value = false
  snapshot.value = null
  graph.value = null
  selected.value = id
  fetchError.value = ''
  void refresh()
}

function chooseSource(event: Event) {
  const source = sources.value.find(s => s.agent_id === (event.target as HTMLSelectElement).value)
  if (source) switchSource(source)
}

async function decide(action: Decision, agent: string, previous?: Replacement) {
  if (!admin.value || !session.value || !signedIn.value || deciding.value || fetchError.value) return
  if (action === 'revoke' ? !sourceID(agent) || !sources.value.some(s => s.agent_id === agent) : !enrollmentID(agent)) return
  let replacement: Replacement | undefined
  if (action === 'replace') {
    const item = view.value?.pending.find(p => p.agent_id === agent)
    const pair = item && replacementFor(item, view.value?.roster)
    if (!pair || !previous || pair.node_id !== previous.node_id || pair.previous_agent_id !== previous.previous_agent_id) {
      decisionMessage.value = ui('申请或原授权已变化，请核对更新后的列表。')
      void refresh()
      return
    }
    replacement = pair
  }
  const active = ++epoch
  pendingRead?.abort()
  deciding.value = true
  loading.value = false
  decisionMessage.value = ''
  let revoked = ''
  try {
    const body = replacement ? { agent_id: agent, previous_agent_id: replacement.previous_agent_id, node_id: replacement.node_id } : { agent_id: agent }
    await request(`collectors/${action}`, session.value.csrf, body)
    if (active !== epoch) return
    revoked = action === 'revoke' ? agent : replacement?.previous_agent_id ?? ''
    const approve = agent.startsWith('ec-') ? ui('已批准。在受信配置中启用 Observer，重新加载并使用对应的 Tailscale 出站后即可上报。')
      : agent.startsWith('fc-')
        ? ui('已批准。正在等待的客户端会自动同步。请在「已授权」核对首次上报。')
        : ui('已批准。请在「已授权」查看首次上报。')
    decisionMessage.value = { approve, replace: ui('已替换授权，原历史已保留。请在「已授权」查看新设备的首次同步。'), deny: ui('已拒绝申请。'), revoke: ui('已移除采集器，历史数据已保留。') }[action]
  } catch (err) {
    if (active !== epoch) return
    const code = err instanceof ApiError ? err.status : 0
    if (code === 401) return sessionRejected()
    decisionMessage.value = code === 409 ? ui('申请或原授权已变化，请核对更新后的列表。')
      : code === 403 ? ui('申请已过期、状态已变化或无权操作。请核对列表。')
      : code === 429 ? ui('请求频繁或采集器已达上限，请稍后核对。') : ui('未确认操作结果，请刷新后核对列表。')
  } finally {
    if (active === epoch) {
      deciding.value = false
      if (revoked && selected.value === revoked) changeSource(action === 'replace' ? agent : '')
      else void refresh()
    }
  }
}

async function refresh() {
  if (loading.value || !signedIn.value || deciding.value) return
  loading.value = true
  const active = epoch
  const read = new AbortController()
  pendingRead = read
  const start = performance.now()
  const wallStart = Date.now()
  let needOverview = false
  try {
    if (alertPage.value) {
      const data = await request<AlertView>('alerts', undefined, undefined, read.signal)
      if (epoch !== active) return
      alertData.value = data
    } else if (relayPage.value) {
      const data = await request<Relays>('derp', undefined, undefined, read.signal)
      if (epoch !== active) return
      relays.value = data
      relayAt.value = Date.now()
    } else if (networkPage.value) {
      const data = await request<NetworkSnapshot>(eventsPage.value ? 'events' : 'topology', undefined, undefined, read.signal)
      if (epoch !== active) return
      graph.value = data
    } else {
      // The server projects every authorized writer independently of the
      // local snapshot selector. Keep both from exactly one response.
      const agent = selected.value
      const withOverview = !readOnly.value && !fullDiagnosis.value && (home.value || !snapshot.value || page.value === 'collectors')
      const data = await request<Snapshot>(sourceRoute(agent, 'snapshot'), undefined, undefined, read.signal,
        withOverview ? 'overview' : fullDiagnosis.value ? 'diagnostics' : undefined)
      if (epoch !== active) return
      // The user can return home while a single-source poll is in flight.
      // Don't replace a good network projection with that partial result.
      if (home.value && !withOverview && !data.overview) {
        needOverview = true
        return
      }
      if (agent && !data.roster?.sources.some(s => s.agent_id === agent)) throw new ApiError(404)
      if (data.roster) {
        const shown = agent || data.collector?.agent_id || data.roster.sources[0]?.agent_id || ''
        if (shown && !sourceID(shown)) throw new ApiError(502)
        if (data.collector && !data.roster.sources.some(s => s.agent_id === shown && s.node_id === data.collector?.node_id
          && s.agent_id === data.collector.agent_id && s.instance_id === data.collector.instance_id)) throw new ApiError(502)
        // A tab's local view never changes the roster or another user's view.
        selected.value = shown
      }
      snapshot.value = data
    }
    monotonicAt = start
    localAt = wallStart
    updateTime()
    fetchError.value = ''
  } catch (err) {
    if (epoch !== active) return
    const code = err instanceof ApiError ? err.status : 0
    if (code === 401 || code === 403) {
      sessionRejected()
      return
    }
    if (alertPage.value) {
      alertData.value = null
      fetchError.value = ui('暂时无法读取私网告警，请确认服务端版本和告警库状态。')
      return
    }
    if (eventsPage.value) {
      graph.value = null
      fetchError.value = code === 404 ? ui('当前服务器未提供事件查询。') : ui('暂时无法读取事件，请刷新重试。')
      return
    }
    if (networkPage.value && (code === 404 || code === 409)) {
      graph.value = null
      fetchError.value = code === 409 ? ui('采集器授权有变化，请重新读取拓扑。') : ui('此服务器不支持全网拓扑。')
      return
    }
    if (home.value && selected.value && code === 404) {
      changeSource('')
      return
    }
    if (home.value && (code === 404 || code === 409)) {
      snapshot.value = null
      fetchError.value = ui('缺少全网快照，请刷新或打开全网拓扑。')
      return
    }
    if (code === 404 && selected.value) {
      sourceNotice.value = ui('所选采集器已不可用，已刷新可用列表。')
      if (page.value === 'detail') location.hash = '#' + section.value
      changeSource('')
      return
    }
    fetchError.value = code === 429 ? ui('请求频繁，请稍后重试。') : ui('无法刷新，请检查网络连接。')
    if (updated.value) fetchError.value += ui(' 当前显示上次取得的快照。')
  } finally {
    if (epoch === active) {
      loading.value = false
      nextCheck = Date.now() + (fetchError.value ? 30000 : display.refresh * 1000)
      if (needOverview) void refresh()
    }
  }
}

function tick() {
  if (relayPage.value) localClock.value = Date.now()
  updateTime()
  if (session.value) remaining.value = Math.max(0, Math.ceil((expires - Date.now()) / 1000))
  if (session.value && Date.now() >= expires && !authBusy.value) {
    clearSession()
    void checkSession()
    return
  }
  if (document.hidden || Date.now() < nextCheck) return
  if (signedIn.value && auto.value) void refresh()
  else if (session.value?.state === 'waiting') void checkSession()
}

function onPageShow(event: PageTransitionEvent) {
  if (event.persisted) {
    clearSession()
    void checkSession()
  }
}

onMounted(() => {
  window.addEventListener('hashchange', routeChanged)
  window.addEventListener('pageshow', onPageShow)
  document.addEventListener('visibilitychange', tick)
  timer = window.setInterval(tick, 1000)
  void checkSession()
})
onUnmounted(() => {
  window.removeEventListener('hashchange', routeChanged)
  window.removeEventListener('pageshow', onPageShow)
  document.removeEventListener('visibilitychange', tick)
  clearInterval(timer)
})
</script>

<template>
  <SignIn v-if="!signedIn" :key="session?.state" :session="session" :busy="authBusy" :error="authError"
    :secure="secure" :remaining="remaining" :retry-logout="!!pendingLogout" @check="checkSession" @submit="signIn"/>
  <div v-else class="shell">
    <aside class="rail">
      <a class="brand" href="#overview"><img src="/observer.svg" alt="" width="34" height="34">Tailnet Observer</a>
      <nav :aria-label="ui('主导航')">
        <span class="rail-heading">{{ ui('监控') }}</span>
        <a href="#overview" :aria-current="page === 'overview' ? 'page' : undefined"><LayoutDashboard/>{{ ui('网络概览') }}</a>
        <a v-if="!readOnly" href="#source" :aria-current="page === 'source' ? 'page' : undefined"><Laptop/>{{ ui('单机概览') }}</a>
        <a href="#nodes" :aria-current="section === 'nodes' ? 'page' : undefined"><Monitor/>{{ ui('节点列表') }}<span v-if="view && !home" class="rail-count">{{ view.nodes.length }}</span></a>
        <a v-if="!readOnly" href="#topology" :aria-current="networkRoute ? 'page' : undefined"><Waypoints/>{{ ui('全网拓扑') }}</a>
        <a href="#links" :aria-current="linkView && !networkRoute ? 'page' : undefined"><Network/>{{ ui('链路视图') }}</a>
        <a v-if="!readOnly" href="#events" :aria-current="eventsPage ? 'page' : undefined"><ListFilter/>{{ ui('事件中心') }}</a>
        <a href="#diagnostics" :aria-current="section === 'diagnostics' ? 'page' : undefined"><Stethoscope/>{{ ui('基础诊断') }}</a>
        <a v-if="admin && (view?.roster || graph?.managed || alertData?.managed || selected || page === 'collectors')" href="#collectors" :aria-current="section === 'collectors' ? 'page' : undefined"><Radio/>{{ ui('采集器') }}<span v-if="view?.pending.length" class="rail-count waiting">{{ view.pending.length }}</span></a>
        <a v-if="admin" href="#alerts" :aria-current="alertPage ? 'page' : undefined"><Bell/>{{ ui('告警中心') }}</a>
        <a v-if="admin" href="#derp" :aria-current="relayPage ? 'page' : undefined"><Server/>{{ ui('私有中继') }}</a>
        <a v-if="!readOnly" href="#settings" :aria-current="settings ? 'page' : undefined"><Settings2/>{{ ui('设置') }}</a>
      </nav>
      <div class="rail-bottom">
        <div class="rail-info">
          <div><Server/>Observer Server<span :class="['dot', { muted: !!fetchError || !updated }]" :title="fetchError || (updated ? ui('上次请求成功') : ui('等待响应'))"></span></div>
          <button @click="help?.showModal()"><ShieldCheck/>{{ readOnly ? ui('只读') : ui('私网') }} · {{ secure ? 'HTTPS' : 'HTTP' }}<CircleHelp/></button>
        </div>
        <div class="account">
          <span class="avatar">{{ session?.username?.charAt(0).toUpperCase() }}</span>
          <div><strong>{{ session?.username }}</strong><span>{{ !admin ? ui('只读用户') : ui('管理员') }}</span></div>
          <button :aria-label="ui('退出登录')" :title="ui('退出登录')" class="icon-button" @click="signOut"><LogOut/></button>
        </div>
      </div>
    </aside>
    <main class="workspace">
      <header class="topbar">
        <div>
          <a v-if="page === 'detail'" class="back" :href="'#' + section"><ArrowLeft/>{{ networkRoute ? ui('返回全网拓扑') : linkView ? (section === 'matrix' ? ui('方向矩阵') : ui('链路拓扑')) : ui('节点列表') }}</a>
          <h1 id="page-title" tabindex="-1">{{ title }}</h1>
          <div class="subtitle">
            <span v-if="updated">{{ ui('更新于') }} {{ timeText(updated) }}</span><span v-else>{{ ui('正在读取快照') }}</span>
            <span class="divider"></span>
            <button @click="help?.showModal()"><ShieldCheck/>{{ secure ? 'HTTPS' : 'HTTP' }} {{ readOnly ? ui('公网只读') : ui('私网') }}</button>
          </div>
        </div>
        <div class="actions">
          <button class="toggle" role="switch" :aria-checked="auto" :aria-label="ui('自动刷新')" @click="auto = !auto; if (auto) refresh()">
            <span class="switch"></span>{{ auto ? ui('每 ') + display.refresh + ui(' 秒刷新') : ui('自动刷新已暂停') }}
          </button>
          <button class="outline" :disabled="loading" @click="refresh"><RefreshCw :class="{ spin: loading }"/>{{ ui('刷新') }}</button>
        </div>
      </header>
      <div v-if="fetchError" class="notice" role="alert"><WifiOff/>{{ fetchError }}<button class="text-link" @click="refresh">{{ ui('重试') }}</button></div>
      <div v-if="sourceNotice" class="notice" role="status">{{ sourceNotice }}<button class="icon-button" :aria-label="ui('关闭提示')" @click="sourceNotice = ''"><X/></button></div>
      <AlertCenter v-if="alertPage && session" :data="alertData" :failed="!!fetchError" :csrf="session.csrf" :now="now" @unauthorized="sessionRejected" @reload="changeSource(selected)"/>
      <PrivateRelays v-else-if="relayPage && session" :value="relays" :failed="!!fetchError" :csrf="session.csrf" :now="localClock" :fetched="relayAt" @unauthorized="sessionRejected" @reload="changeSource(selected)"/>
      <Preferences v-else-if="settings && session" :session="session" @unauthorized="sessionRejected"/>
      <ActivityView v-else-if="eventsPage && graph" :data="graph" :now="now"/>
      <NetworkView v-else-if="networkPage && graph" :data="graph" :now="now" :detail="networkNode"/>
      <NetworkPreview v-else-if="home && snapshot" :snapshot="snapshot.overview" :now="now" :error="!!fetchError" :admin="admin"/>
      <div v-else-if="!home && page !== 'collectors' && view?.roster?.sources.length === 0" class="empty panel" role="status">
        <Radio/>{{ ui('暂无已授权的采集器。') }}
        <a v-if="admin" class="text-link" href="#collectors">{{ ui('管理采集器') }}<ChevronRight/></a>
      </div>
      <template v-else-if="view && !home">
        <div v-if="!networkRoute && page !== 'overview' && page !== 'collectors' && sources.length > 1 && activeSource" class="source-bar">
          <label><Radio/>{{ ui('采集视角') }}
            <select :aria-label="ui('采集视角')" :value="activeSource.agent_id" :disabled="deciding" @change="chooseSource">
              <option v-for="s in sources" :key="s.agent_id" :value="s.agent_id">{{ modeName(s) }} · {{ s.machine_name ? s.machine_name + ' · ' : '' }}{{ s.node_id }}</option>
            </select>
          </label>
          <span>{{ sourceState(activeSource, view.now) }}</span>
          <a v-if="admin" class="text-link" href="#collectors">{{ ui('管理采集器') }}<ChevronRight/></a>
        </div>
        <div v-if="page !== 'collectors' && view.warnings.length" class="notice" role="status"><AlertTriangle/><div><p v-for="msg in view.warnings" :key="msg">{{ msg }}</p></div></div>
        <Collectors v-if="admin && page === 'collectors'" :view="view" :busy="deciding || !!fetchError" :message="decisionMessage"
          @choose="switchSource" @decide="decide" @dismiss="decisionMessage = ''" @unauthorized="sessionRejected"/>
        <Overview v-if="page === 'source' || readOnly && page === 'overview'" :view="view" :error="!!fetchError"/>
        <Diagnostics v-if="page === 'diagnostics'" :view="view" :full="fullDiagnosis" :snapshot="snapshot!"/>
        <KeepAlive><Nodes v-if="page === 'nodes'" :view="view"/></KeepAlive>
        <KeepAlive><Links v-if="linkView && page !== 'detail'" :view="view" :matrix="section === 'matrix'"/></KeepAlive>
        <NodeDetail v-if="page === 'detail'" :view="view" :id="current" :agent="selected" :refreshed="snapshot!.server_time" @unauthorized="sessionRejected" @reverse="switchSource"/>
      </template>
      <div v-else class="empty panel" role="status">
        <RefreshCw v-if="loading || deciding" class="spin"/><WifiOff v-else/>
        {{ deciding ? ui('正在更新采集器授权…') : loading ? ui('正在读取节点和链路…') : ui('暂时无法读取快照') }}
        <button class="text-link" v-if="!loading && selected && !networkRoute && !home" @click="changeSource('')">{{ ui('重新选择采集器') }}</button>
      </div>
      <footer v-if="!settings && !relayPage && !alertPage">Observer <template v-if="networkPage || home || page === 'collectors'">{{ ui('全部采集器') }}</template><template v-else-if="activeSource">{{ modeName(activeSource) }}</template> <ChevronRight/> {{ ui('时间按浏览器本地时区显示') }}</footer>
    </main>
    <dialog ref="help" aria-labelledby="private-title">
      <div class="panel-head"><h2 id="private-title">{{ readOnly ? ui('公网只读访问说明') : ui('私网访问说明') }}</h2><button class="icon-button" :aria-label="ui('关闭')" @click="help?.close()"><X/></button></div>
      <p v-if="readOnly">{{ ui('当前经 Tunnel 访问。此账号仅可查看监控数据。请在受信任的私网入口批准或撤销采集器。') }}</p>
      <p v-else-if="secure">{{ ui('方案 C 使用 Tailnet 内的 HTTPS。请核对域名、证书及私网连接。') }}</p>
      <p v-else>{{ ui('方案 A 通过 WireGuard 保护私网传输。HTTP 没有独立的应用层 TLS 身份验证，Cookie 不带 Secure 属性。请仅从可信设备访问并确认目标地址和 Tailnet 连接。') }}</p>
      <p>{{ ui('会话 30 分钟后到期。页面刷新和上报周期可分别设置，刷新不会触发网络探测。') }}</p>
      <p>{{ ui('每个视角展示该采集器看见的设备和选定路径。反向链路来自对端自己的上报。仅对端表示当前服务没有该设备的本机注册记录，无法判断设备是否安装软件。在线状态独立于流量活动和密钥到期时间。快照过期后，节点状态显示未知。') }}</p>
      <p v-if="!readOnly">{{ ui('同一节点可有独立的 Lite、Full 和 Embedded 视角。Full 和 Embedded 的路径流量和切换事件见链路详情。各采集器的流量不会相加。') }}</p>
      <p><a class="text-link" href="/licenses.txt" rel="noopener" target="_blank">{{ ui('前端依赖许可') }}</a> · <a class="text-link" href="/notices.txt" rel="noopener" target="_blank">{{ ui('第三方声明') }}</a></p>
    </dialog>
  </div>
</template>
