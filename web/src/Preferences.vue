<script setup lang="ts">
import { ui } from './locale'
import { computed, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import { Check, CircleAlert, Languages, Monitor, Moon, Plus, Radio, RotateCw, SlidersHorizontal, Sun, Trash2, UserRound, Users, X } from '@lucide/vue'
import { ApiError, request, type Session } from './api'
import LocalFull from './LocalFull.vue'
import StorageStatus from './StorageStatus.vue'
import HostCollector from './HostCollector.vue'
import { display, prefer, locales, themes, refreshOptions, reportOptions, storageUnavailable } from './preferences'

interface Settings { storage?: unknown; report_seconds: typeof reportOptions[number]; readers: string[]; sessions: number; receiver_mode?: 'host' | 'standalone'; host_collection?: boolean }
const props = defineProps<{ session: Session }>()
const emit = defineEmits<{ unauthorized: [] }>()
const admin = computed(() => !props.session.read_only && !props.session.viewer)
const config = shallowRef<Settings>()
const nextMode = computed(() => config.value?.receiver_mode === 'host' ? 'standalone' : 'host')
const proposed = ref<Settings['report_seconds']>(30)
const busy = ref(false)
const error = ref('')
const result = ref('')
const dialogError = ref('')
const modal = ref<HTMLDialogElement>()
const actionLabel = {
  get owner() { return ui('修改管理员账号') }, get create() { return ui('添加只读账号') }, get reset() { return ui('重设密码') }, get delete() { return ui('移除只读账号') }, get signout() { return ui('退出其他会话') },
}
const tone = { get system() { return ui('跟随系统') }, get light() { return ui('浅色') }, get dark() { return ui('深色') } }
const action = ref<keyof typeof actionLabel>('create')
const name = ref('')
const current = ref('')
const next = ref('')
const confirmation = ref('')
const needsNew = computed(() => ['create', 'reset', 'owner'].includes(action.value))
const lifecycle = new AbortController()
const loginName = /^[a-zA-Z0-9][a-zA-Z0-9._-]{2,31}$/
function failure(err: unknown, editing = false) {
  if (lifecycle.signal.aborted) return
  const code = err instanceof ApiError ? err.status : 0
  if (code === 401 || code === 403) return emit('unauthorized')
  const message = code === 429 ? ui('操作频繁，请稍后重试。')
    : code === 422 ? ui('管理员密码不正确。')
      : code === 409 ? (editing ? ui('账号冲突或已变更，请核对列表。') : ui('上报周期已被修改，请重新读取。'))
        : code === 400 ? ui('请检查账号或密码格式。') : ui('未能确认操作结果，请重新读取后核对。')
  if (editing) dialogError.value = message
  else error.value = message
}
async function readConfig(save = false, keepStatus = false, storageOnly = false) {
  if (!admin.value || busy.value || lifecycle.signal.aborted) return
  const payload = save && config.value ? { report_seconds: proposed.value, previous_seconds: config.value.report_seconds } : undefined
  busy.value = true
  error.value = ''
  if (!keepStatus) result.value = ''
  try {
    const data = await request<Settings>('settings', payload ? props.session.csrf : undefined, payload, lifecycle.signal)
    if (!data || !reportOptions.includes(data.report_seconds) || !Number.isInteger(data.sessions) || data.sessions < 1 ||
      !Array.isArray(data.readers) || data.readers.length > 16 || data.readers.some(n => typeof n !== 'string' || !loginName.test(n))) throw new ApiError(502)
    if (storageOnly && config.value) {
      config.value = { ...config.value, storage: data.storage }
      return
    }
    config.value = data
    proposed.value = data.report_seconds
    if (payload) result.value = ui('已保存。兼容的采集器将在下一次私网上报成功后应用新周期。')
  } catch (e) { failure(e) }
  finally { busy.value = false }
}
function clearPasswords() {
  current.value = next.value = confirmation.value = ''
}
function edit(kind: keyof typeof actionLabel, user = '') {
  if (!admin.value || busy.value) return
  clearPasswords()
  dialogError.value = result.value = error.value = ''
  name.value = user
  action.value = kind
  modal.value?.showModal()
}
async function submit() {
  if (!admin.value || busy.value || !modal.value?.open) return
  dialogError.value = ''
  if (action.value !== 'signout' && !loginName.test(name.value)) {
    dialogError.value = ui('账号需为 3–32 位字母、数字、点、下划线或短横线，以字母或数字开头。')
    return
  }
  if (needsNew.value && (!next.value.trim() || [...next.value].length < 12 || [...next.value].length > 128 || next.value === current.value)) {
    dialogError.value = ui('请用 12–128 个字符，且与当前管理员密码不同。')
    return
  }
  if (needsNew.value && next.value !== confirmation.value) {
    dialogError.value = ui('两次输入的密码不一致。')
    return
  }
  busy.value = true
  let saved = false
  try {
    const write = request('accounts', props.session.csrf, {
      action: action.value, username: name.value, current_password: current.value, new_password: next.value,
    }, lifecycle.signal)
    clearPasswords()
    await write
    saved = true
  } catch (e) { failure(e, true) }
  finally { busy.value = false }
  if (lifecycle.signal.aborted || !saved) return
  modal.value?.close()
  if (action.value === 'owner') return emit('unauthorized')
  result.value = action.value === 'signout' ? ui('其他管理员会话已退出。') : ui('账号已更新，受影响的旧会话已失效。')
  await readConfig(false, true)
}
onMounted(() => { void readConfig() })
onUnmounted(() => { lifecycle.abort(); clearPasswords() })
</script>

<template>
  <div class="settings-grid">
    <section class="panel preferences">
      <h2><SlidersHorizontal/>{{ ui('显示与刷新') }}</h2>
      <p class="hint">{{ ui('仅在当前浏览器生效') }}</p>
      <div class="option-block">
        <b>{{ ui('外观') }}</b>
        <div class="themes" role="group" :aria-label="ui('外观')">
          <button v-for="item in themes" :key="item" :aria-pressed="display.theme === item" @click="prefer('theme', item)">
            <span class="swatch" :class="item"><i/><i/><i/></span>
            <span><component :is="item === 'system' ? Monitor : item === 'light' ? Sun : Moon"/>{{ tone[item] }}</span>
          </button>
        </div>
      </div>
      <label class="pref-row"><span><Languages/>{{ ui('界面语言') }}</span>
        <select :aria-label="ui('界面语言')" :value="display.locale" @change="prefer('locale', ($event.target as HTMLSelectElement).value as typeof display.locale)">
          <option v-for="code in locales" :key="code" :value="code">{{ code === 'zh-CN' ? '简体中文' : 'English' }}</option>
        </select>
      </label>
      <label class="pref-row"><span><RotateCw/>{{ ui('页面刷新周期') }}</span>
        <select :aria-label="ui('页面刷新周期')" :value="display.refresh" @change="prefer('refresh', +($event.target as HTMLSelectElement).value as typeof display.refresh)">
          <option v-for="n in refreshOptions" :key="n" :value="n">{{ n }} {{ ui('秒') }}</option>
        </select>
      </label>
      <p v-if="storageUnavailable" class="hint">{{ ui('浏览器不支持保存偏好，设置仅在本页生效。') }}</p>
    </section>
    <section v-if="admin" class="panel preferences">
      <h2><Radio/>{{ ui('采集器上报') }}</h2>
      <p class="hint">{{ ui('适用于本服务端已批准的兼容 Lite 和 Full 客户端') }}</p>
      <div class="option-block">
        <b>{{ ui('上报周期') }}</b>
        <div class="periods" role="group" :aria-label="ui('上报周期')">
          <button v-for="n in reportOptions" :key="n" :aria-pressed="proposed === n" :disabled="busy || !config" @click="proposed = n">{{ n }} {{ ui('秒') }}</button>
        </div>
      </div>
      <p class="hint">{{ ui('更短的周期会增加流量、存储和耗电。旧版和移动采集器沿用原周期。修改周期不会启用主动测量。') }}</p>
      <div class="pref-foot">
        <span v-if="config">{{ ui('目标周期') }} {{ config.report_seconds }} {{ ui('秒') }}</span>
        <button class="primary" :disabled="busy || !config || proposed === config.report_seconds" @click="readConfig(true)"><Check/>{{ ui('保存上报周期') }}</button>
      </div>
    </section>
    <section v-else class="panel preferences">
      <h2><UserRound/>{{ ui('只读账号') }}</h2>
      <div class="account-row">{{ session.username }}</div>
      <p class="hint">{{ ui('可查看监控信息和调整显示偏好。更改密码请联系管理员。') }}</p>
    </section>
    <section v-if="admin && (config?.receiver_mode === 'host' || config?.receiver_mode === 'standalone')" class="panel preferences receiver-mode">
      <div class="pref-heading">
        <h2><Monitor/>{{ ui('接收端身份') }}</h2>
        <span class="badge green">{{ config.receiver_mode === 'host' ? ui('复用宿主机') : ui('独立节点') }}</span>
      </div>
      <p class="hint">{{ config.receiver_mode === 'host' ? ui('接收端使用本机的 Tailscale 地址。业务和上报可能共用一条链路，无法按用途拆分流量。') : ui('接收端使用自己的 Tailscale 身份和地址。宿主机联网时会在网络中另占一个节点。') }}</p>
      <details>
        <summary>{{ ui('如何切换模式') }}</summary>
        <p class="hint">{{ ui('在 Linux 服务器上用接收端服务账号操作。DIR 表示当前服务的状态根目录。') }}</p>
        <ol class="mode-guide hint">
          <li>{{ ui('查看目标模式是否已配对。') }}<code>observer-server server-mode DIR status</code></li>
          <li>{{ ui('仅在目标为 not-paired 时配对。使用 HTTPS 时按部署方案追加证书域名参数。') }}<code>observer-server server-init DIR --mode {{ nextMode }}</code></li>
          <li>{{ ui('在可中断时申请切换。核对 pending 后由管理员重启接收端，再用 status 确认结果。') }}<code>observer-server server-mode DIR switch {{ nextMode }}</code></li>
        </ol>
        <p class="hint">{{ ui('重启前可用 observer-server server-mode DIR cancel 取消。重启会结束面板会话，访问地址可能改变。') }}</p>
        <p class="hint">{{ ui('每种模式分别保存账号、授权和历史。切换后使用对应的面板地址和采集器配置，切回可查看原历史。') }}</p>
      </details>
    </section>
    <LocalFull v-if="admin && (config?.receiver_mode === 'host' || config?.receiver_mode === 'standalone')"
      :mode="config.receiver_mode" :csrf="session.csrf" @unauthorized="emit('unauthorized')"/>
    <HostCollector v-if="admin && config?.receiver_mode === 'host' && config.host_collection"
      :csrf="session.csrf" @unauthorized="emit('unauthorized')"/>
    <StorageStatus v-if="admin && config?.storage !== undefined" :reading="config.storage" :busy="busy" @refresh="readConfig(false, true, true)"/>
    <div v-if="result || error" class="pref-feedback panel" :class="{ caution: error }" role="status">
      <component :is="error ? CircleAlert : Check"/>{{ error || result }}
      <button v-if="error" class="text-link" :disabled="busy" @click="readConfig()">{{ ui('重新读取') }}</button>
    </div>
    <section v-if="admin" class="panel preferences accounts">
      <div class="pref-heading">
        <h2><Users/>{{ ui('账号管理') }}</h2>
        <button class="outline" :disabled="busy || !config || config.readers.length >= 16" @click="edit('create')"><Plus/>{{ ui('添加只读账号') }}</button>
      </div>
      <p class="hint">{{ ui('只读账号可查看私网监控。设备访问规则仍然生效，账号无法审批采集器或修改服务端设置。') }}</p>
      <div class="account-row">
        <span class="account-id"><span class="avatar">{{ session.username?.charAt(0).toUpperCase() }}</span><b>{{ session.username }}</b><small>{{ ui('管理员') }}</small></span>
        <span class="hint" v-if="config">{{ config.sessions }} {{ config.sessions === 1 && display.locale === 'en' ? 'active session' : ui('个活动会话') }}</span>
        <span class="pref-actions">
          <button class="text-link" :disabled="busy || !config" @click="edit('owner', session.username)">{{ ui('修改账号或密码') }}</button>
          <button class="text-link" :disabled="busy || !config || config.sessions <= 1" @click="edit('signout')">{{ ui('退出其他会话') }}</button>
        </span>
      </div>
      <div v-for="user in config?.readers" :key="user" class="account-row">
        <span class="account-id"><span class="avatar">{{ user.charAt(0).toUpperCase() }}</span><b>{{ user }}</b><small>{{ ui('只读') }}</small></span>
        <span class="pref-actions">
          <button class="text-link" :disabled="busy" @click="edit('reset', user)">{{ ui('重设密码') }}</button>
          <button class="text-link destructive" :disabled="busy" @click="edit('delete', user)"><Trash2/>{{ ui('移除') }}</button>
        </span>
      </div>
      <p class="pref-foot" v-if="config">{{ ui('只读账号') }} {{ config.readers.length }} / 16
        <button class="text-link" :disabled="busy" @click="readConfig()"><RotateCw/>{{ ui('刷新列表') }}</button>
      </p>
    </section>
    <dialog v-if="admin" ref="modal" class="account-edit preference-dialog" aria-labelledby="edit-title"
      @cancel="busy && $event.preventDefault()" @close="clearPasswords">
      <div class="pref-heading"><h2 id="edit-title">{{ actionLabel[action] }}</h2>
        <button class="icon-button" :aria-label="ui('关闭')" :disabled="busy" @click="modal?.close()"><X/></button></div>
      <p v-if="action === 'owner'">{{ ui('保存后，所有管理员会话都会失效，包括当前登录。') }}</p>
      <p v-if="action === 'delete'">{{ ui('该账号将无法继续查看面板，现有会话会立即失效。') }}</p>
      <p v-if="action === 'signout'">{{ ui('保留当前登录，退出其他管理员会话。') }}</p>
      <form @submit.prevent="submit">
        <label v-if="action !== 'signout'">{{ ui('账号名称') }}
          <input v-model="name" required maxlength="32" autocomplete="off" autocapitalize="off" spellcheck="false" :readonly="action === 'reset' || action === 'delete'">
        </label>
        <label>{{ ui('当前管理员密码') }}<input v-model="current" type="password" required maxlength="256" autocomplete="current-password"></label>
        <template v-if="needsNew">
          <label>{{ ui('新密码') }}<input v-model="next" type="password" required maxlength="256" autocomplete="new-password" :placeholder="ui('12–128 个字符')"></label>
          <label>{{ ui('确认新密码') }}<input v-model="confirmation" type="password" required maxlength="256" autocomplete="new-password"></label>
        </template>
        <div role="alert" v-if="dialogError" class="destructive">{{ dialogError }}</div>
        <div class="pref-actions">
          <button class="outline" type="button" :disabled="busy" @click="modal?.close()">{{ ui('取消') }}</button>
          <button class="primary" type="submit" :class="{ remove: action === 'delete' }" :disabled="busy">{{ action === 'delete' ? ui('确认移除') : action === 'signout' ? ui('确认退出') : ui('保存账号') }}</button>
        </div>
      </form>
    </dialog>
  </div>
</template>
