<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Activity, RotateCw, X } from '@lucide/vue'
import { ui } from './locale'
import { ApiError, request } from './api'

type Mode = 'agent-full' | 'agent-lite'
interface Status {
  state: 'off' | 'starting' | 'unavailable' | 'collecting'
  mode?: Mode
  agent_id?: string
  last_sample?: string
}

const props = defineProps<{ csrf: string }>()
const emit = defineEmits<{ unauthorized: [] }>()
const selected = ref<Mode>('agent-full')
const view = ref<Status>()
const password = ref('')
const busy = ref(false)
const error = ref('')
const dialog = ref<HTMLDialogElement>()
const controller = new AbortController()
const signal = controller.signal
const disabled = computed(() => view.value?.state === 'off')
const mode = computed(() => (view.value?.mode ?? selected.value) === 'agent-full' ? 'Full' : 'Lite')
const label = computed(() => {
  switch (view.value?.state) {
    case 'off': return ui('尚未开启')
    case 'collecting': return ui('已收到本机样本')
    case 'unavailable': return ui('本机采集异常')
    case 'starting': return ui('正在等待本机首报')
    default: return busy.value ? ui('正在检查') : ui('状态未知')
  }
})
let timer: number | undefined
let retries = 0
function failure(e: unknown) {
  if (signal.aborted) return
  const status = e instanceof ApiError ? e.status : 0
  if (status === 401 || status === 403) return emit('unauthorized')
  if (status === 422) error.value = ui('管理员密码不正确。')
  else if (status === 429) error.value = ui('操作频繁，请稍后重试。')
  else {
    dialog.value?.close()
    view.value = undefined
    error.value = ui('未能确认本机采集状态，请重新查询。')
  }
}
async function readStatus() {
  const data = await request<Status>('host-collector', undefined, undefined, signal)
  if (!data || !['off', 'starting', 'collecting', 'unavailable'].includes(data.state) ||
    (data.state === 'off' ? data.agent_id || data.mode || data.last_sample :
      !data.agent_id || !/^[lf]c-[0-9a-f]{32}$/.test(data.agent_id) ||
      data.mode !== (data.agent_id[0] === 'f' ? 'agent-full' : 'agent-lite')) ||
    (data.state === 'collecting' && !data.last_sample) ||
    (data.last_sample && !Number.isFinite(Date.parse(data.last_sample)))) throw new ApiError(502)
  view.value = data
  if (!signal.aborted && data.state !== 'off') {
    const delay = data.state === 'starting' && retries++ < 4 ? 3000 : 30000
    timer = window.setTimeout(refresh, delay)
  }
}
async function refresh() {
  if (busy.value || dialog.value?.open || signal.aborted) return
  window.clearTimeout(timer)
  busy.value = true
  error.value = ''
  try { await readStatus() }
  catch (e) { failure(e) }
  finally { busy.value = false }
}
function confirmChange() {
  if (busy.value || !view.value) return
  window.clearTimeout(timer)
  password.value = ''
  error.value = ''
  dialog.value?.showModal()
}
function close() {
  password.value = ''
  if (!busy.value && view.value && !disabled.value && !signal.aborted) void refresh()
}
async function apply() {
  if (busy.value || !view.value || !dialog.value?.open || signal.aborted) return
  busy.value = true
  error.value = ''
  try {
    const write = disabled.value
      ? request('host-collector', props.csrf, { mode: selected.value, current_password: password.value }, signal)
      : request('collectors/revoke', props.csrf, { agent_id: view.value.agent_id }, signal)
    password.value = ''
    await write
    dialog.value?.close()
    retries = 0
    await readStatus()
  } catch (e) { failure(e) }
  finally { busy.value = false }
}
onMounted(refresh)
onUnmounted(() => {
  window.clearTimeout(timer)
  controller.abort()
  password.value = ''
})
</script>

<template>
  <section class="panel preferences host-collector" aria-labelledby="host-title">
    <div class="pref-heading">
      <h2 id="host-title"><Activity/>{{ ui('接收端本机采集') }}</h2>
      <span role="status" class="badge" :class="{ green: view?.state === 'collecting' }">{{ label }}</span>
    </div>
    <p class="hint">{{ ui('在当前节点读取本机和可见对端，按上报周期直接入库。无需额外登录或网络注册。') }}</p>
    <template v-if="disabled">
      <div class="periods" role="group" :aria-label="ui('本机采集模式')">
        <button :aria-pressed="selected === 'agent-full'" @click="selected = 'agent-full'">Full</button>
        <button :aria-pressed="selected === 'agent-lite'" @click="selected = 'agent-lite'">Lite</button>
      </div>
      <p class="hint">{{ selected === 'agent-full' ? ui('需要正在运行的 Observer Full，可记录路径及区间流量。') : ui('适用于原版 Tailscale，记录设备和路径，不读取 Full 计数器。') }}</p>
    </template>
    <p v-if="view?.state === 'unavailable'" class="hint">{{ ui('请核对系统客户端、节点身份和采集模式。更换模式前需撤销当前授权。') }}</p>
    <button v-if="view" :class="disabled ? 'primary' : 'outline'" :disabled="busy" @click="confirmChange">
      {{ disabled ? ui('开启本机采集') : ui('撤销本机采集') }}
    </button>
    <p v-if="error && !dialog?.open" class="destructive" role="alert">{{ error }}</p>
    <div class="pref-foot">
      <span>{{ view && !disabled ? mode : ui('仅被动采集') }}<template v-if="view?.last_sample"> · {{ ui('最近采集') }} {{ new Date(view.last_sample).toLocaleString() }}</template></span>
      <button class="text-link" :disabled="busy" @click="refresh"><RotateCw/>{{ ui('重新查询') }}</button>
    </div>
    <dialog ref="dialog" class="preference-dialog" aria-labelledby="host-confirm" @cancel="busy && $event.preventDefault()" @close="close">
      <div class="pref-heading">
        <h2 id="host-confirm">{{ disabled ? ui('开启本机采集') : ui('撤销本机采集') }} · {{ mode }}</h2>
        <button class="icon-button" :disabled="busy" :aria-label="ui('关闭')" @click="dialog?.close()"><X/></button>
      </div>
      <form @submit.prevent="apply">
        <template v-if="disabled">
          <p>{{ ui('授权持续生效，重启后继续采集。可在此处撤销，不影响 VPN。') }}</p>
          <label>{{ ui('面板管理员密码') }}<input v-model="password" type="password" autocomplete="current-password" maxlength="512" required></label>
        </template>
        <p v-else>{{ ui('停止本机采集并移出活动列表，保留已有历史。重新开启会建立新授权。') }}</p>
        <div v-if="error" role="alert" class="destructive">{{ error }}</div>
        <div class="pref-actions">
          <button type="button" class="outline" :disabled="busy" @click="dialog?.close()">{{ ui('取消') }}</button>
          <button class="primary" :disabled="busy || (disabled && !password)">{{ disabled ? ui('确认开启') : ui('确认撤销') }}</button>
        </div>
      </form>
    </dialog>
  </section>
</template>
