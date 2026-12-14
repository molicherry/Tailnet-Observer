<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import { AlertTriangle, ArrowLeft, ChevronRight, CircleHelp, LayoutDashboard, LogOut, Monitor, Network, RefreshCw, Server, ShieldCheck, WifiOff, X } from '@lucide/vue'
import { ApiError, request, type Session } from './api'
import { project, timeText, type Snapshot } from './model'
import SignIn from './SignIn.vue'
import Overview from './Overview.vue'
import Nodes from './Nodes.vue'
import Links from './Links.vue'
import NodeDetail from './NodeDetail.vue'

const secure = location.protocol === 'https:'
const session = shallowRef<Session | null>(null)
const snapshot = shallowRef<Snapshot | null>(null)
const authBusy = ref(false)
const pendingLogout = ref('')
const remaining = ref(0)
const loading = ref(false)
const auto = ref(true)
const authError = ref('')
const fetchError = ref('')
const help = ref<HTMLDialogElement>()
const hash = ref(window.location.hash)
const route = computed(() => /^#(nodes|links|matrix)(?:\/(.*))?$/.exec(hash.value))
const section = computed(() => route.value?.[1] || 'overview')
const page = computed(() => route.value?.[2] !== undefined ? 'detail' : section.value)
const current = computed(() => route.value?.[2] || '')
const linkView = computed(() => section.value === 'links' || section.value === 'matrix')
const title = computed(() => page.value === 'detail' ? (linkView.value ? '链路详情' : '节点详情')
  : linkView.value ? '链路视图' : page.value === 'nodes' ? '节点列表' : '网络概览')
const signedIn = computed(() => session.value?.state === 'authenticated')
const now = ref(Date.now())
const view = computed(() => snapshot.value && project(snapshot.value, now.value))
let localAt = 0
let monotonicAt = 0
let expires = 0
let nextCheck = 0
let epoch = 0
let timer: number

function routeChanged() {
  hash.value = window.location.hash
  window.scrollTo(0, 0)
  document.title = title.value + ' · Tailnet Observer'
  document.getElementById('page-title')?.focus({ preventScroll: true })
}

function clearSession() {
  epoch++
  session.value = null
  snapshot.value = null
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
    authError.value = err instanceof ApiError && err.status === 429 ? '请求过于频繁，请稍后再试。' : '连接失败，请检查私网连接和设备访问权限。'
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
    let message = '无法完成登录，请检查私网连接。'
    if (code === 400) message = '用户名或密码格式不符合要求。'
    if (code === 401) message = '用户名、密码有误或会话已过期。'
    if (code === 429) message = '尝试次数过多，请等待一分钟后重试。'
    if (code === 403 || code === 409 || code === 401 && s.state === 'setup') {
      authBusy.value = false
      await checkSession()
      message = '浏览器授权已变化，请确认当前状态。'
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
      authError.value = '未能确认服务器注销。请重试退出或清除此站点 Cookie。'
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
  if (snapshot.value) {
    const elapsed = Math.max(0, Date.now() - localAt, performance.now() - monotonicAt)
    now.value = Date.parse(snapshot.value.server_time) + elapsed
  }
}

async function refresh() {
  if (loading.value || !signedIn.value) return
  loading.value = true
  const active = epoch
  const start = performance.now()
  const wallStart = Date.now()
  try {
    const data = await request<Snapshot>('snapshot')
    if (epoch !== active) return
    snapshot.value = data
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
    fetchError.value = code === 429 ? '请求频繁，请稍后重试。' : '无法刷新，请检查私网连接。'
    if (snapshot.value) fetchError.value += ' 当前显示上次取得的快照。'
  } finally {
    if (epoch === active) {
      loading.value = false
      nextCheck = Date.now() + (fetchError.value ? 30000 : 15000)
    }
  }
}

function tick() {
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
      <nav aria-label="主导航">
        <span class="rail-heading">监控</span>
        <a href="#overview" :aria-current="page === 'overview' ? 'page' : undefined"><LayoutDashboard/>网络概览</a>
        <a href="#nodes" :aria-current="section === 'nodes' ? 'page' : undefined"><Monitor/>节点列表<span v-if="view" class="rail-count">{{ view.nodes.length }}</span></a>
        <a href="#links" :aria-current="linkView ? 'page' : undefined"><Network/>链路视图</a>
      </nav>
      <div class="rail-bottom">
        <div class="rail-info">
          <div><Server/>Observer Server<span :class="['dot', { muted: !!fetchError || !view }]" :title="fetchError || (view ? '上次请求成功' : '等待响应')"></span></div>
          <button @click="help?.showModal()"><ShieldCheck/>私网 · {{ secure ? 'HTTPS' : 'HTTP' }}<CircleHelp/></button>
        </div>
        <div class="account">
          <span class="avatar">{{ session?.username?.charAt(0).toUpperCase() }}</span>
          <div><strong>{{ session?.username }}</strong><span>管理员</span></div>
          <button aria-label="退出登录" title="退出登录" class="icon-button" @click="signOut"><LogOut/></button>
        </div>
      </div>
    </aside>
    <main class="workspace">
      <header class="topbar">
        <div>
          <a v-if="page === 'detail'" class="back" :href="'#' + section"><ArrowLeft/>{{ linkView ? (section === 'matrix' ? '方向矩阵' : '链路拓扑') : '节点列表' }}</a>
          <h1 id="page-title" tabindex="-1">{{ title }}</h1>
          <div class="subtitle">
            <span v-if="snapshot">更新于 {{ timeText(snapshot.server_time) }}</span><span v-else>正在读取私有快照</span>
            <span class="divider"></span>
            <button @click="help?.showModal()"><ShieldCheck/>{{ secure ? 'HTTPS' : 'HTTP' }} 私网</button>
          </div>
        </div>
        <div class="actions">
          <button class="toggle" role="switch" :aria-checked="auto" aria-label="自动刷新" @click="auto = !auto; if (auto) refresh()">
            <span class="switch"></span>{{ auto ? '每 15 秒刷新' : '自动刷新已暂停' }}
          </button>
          <button class="outline" :disabled="loading" @click="refresh"><RefreshCw :class="{ spin: loading }"/>刷新</button>
        </div>
      </header>
      <div v-if="fetchError" class="notice" role="alert"><WifiOff/>{{ fetchError }}<button class="text-link" @click="refresh">重试</button></div>
      <template v-if="view">
        <div v-if="view.warnings.length" class="notice" role="status"><AlertTriangle/><div><p v-for="msg in view.warnings" :key="msg">{{ msg }}</p></div></div>
        <Overview v-if="page === 'overview'" :view="view" :error="!!fetchError"/>
        <KeepAlive><Nodes v-if="page === 'nodes'" :view="view"/></KeepAlive>
        <KeepAlive><Links v-if="linkView && page !== 'detail'" :view="view" :matrix="section === 'matrix'"/></KeepAlive>
        <NodeDetail v-if="page === 'detail'" :view="view" :id="current" :refreshed="snapshot!.server_time" @unauthorized="sessionRejected"/>
      </template>
      <div v-else class="empty panel" role="status">
        <RefreshCw v-if="loading" class="spin"/><WifiOff v-else/>
        {{ loading ? '正在读取节点和链路…' : '暂时无法读取快照' }}
      </div>
      <footer>Observer Lite <ChevronRight/> 被动采集 <span class="divider"></span> 时间按浏览器本地时区显示</footer>
    </main>
    <dialog ref="help" aria-labelledby="private-title">
      <div class="panel-head"><h2 id="private-title">私网访问说明</h2><button class="icon-button" aria-label="关闭" @click="help?.close()"><X/></button></div>
      <p v-if="secure">方案 C 使用 Tailnet 内的 HTTPS。请核对域名、证书及私网连接。</p>
      <p v-else>方案 A 通过 WireGuard 保护私网传输。HTTP 没有独立的应用层 TLS 身份验证，Cookie 不带 Secure 属性。请仅从可信设备访问并确认目标地址和 Tailnet 连接。</p>
      <p>会话 30 分钟后到期。页面每 15 秒读取一次数据库，Lite 每 30 秒采样。刷新不会触发网络探测。</p>
      <p>当前只展示单台 Lite 看到的节点和它选中的路径。优先使用 Tailscale 机器名，也可以按节点 ID 搜索。在线状态独立于流量活动和密钥到期时间。快照过期后，节点状态显示未知。</p>
      <p><a class="text-link" href="/licenses.txt" rel="noopener" target="_blank">前端依赖许可</a> · <a class="text-link" href="/notices.txt" rel="noopener" target="_blank">第三方声明</a></p>
    </dialog>
  </div>
</template>
