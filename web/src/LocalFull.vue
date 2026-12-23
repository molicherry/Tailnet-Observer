<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { Download, Package, RotateCw, ShieldCheck, X } from '@lucide/vue'
import { ui } from './locale'
import { ApiError, request } from './api'
import { authorizeLocalFull, connectLocalFull, localFullStatus, type LocalFullStatus } from './localFull'

const props = defineProps<{ mode: 'host' | 'standalone'; csrf: string }>()
const emit = defineEmits<{ unauthorized: [] }>()
const status = ref<LocalFullStatus>()
const stage = computed(() => status.value?.state)
const guide = ref(false)
const busy = ref(false)
const message = ref('')
const password = ref('')
const dialog = ref<HTMLDialogElement>()
const controller = new AbortController()
const signal = controller.signal
let timer: number | undefined
const caption = computed(() => {
  switch (stage.value) {
    case 'installed': return ui('已检测到 Full')
    case 'existing': return ui('已有系统客户端')
    case 'ready': return ui('已获本机授权')
    case 'unarmed': return ui('需要本机授权')
    case 'installing': return ui('正在安装')
    case 'unsupported': return ui('不支持本机安装')
    case 'review': return ui('需在本机核查')
    default: return busy.value ? ui('正在检查') : ui('状态未知')
  }
})
const steps = computed(() => {
  if (stage.value === 'installed' && props.mode === 'standalone') return connectLocalFull
  if (stage.value === 'unarmed' && guide.value) return authorizeLocalFull
  return ''
})
function rejected(e: unknown) {
  if (signal.aborted) return
  const code = e instanceof ApiError ? e.status : 0
  if (code === 401 || code === 403) return emit('unauthorized')
  if (code === 422) message.value = ui('管理员密码不正确。')
  else if (code === 429) message.value = ui('操作频繁，请稍后重试。')
  else {
    status.value = undefined
    dialog.value?.close()
    message.value = code === 409 ? ui('本机授权或安装条件已改变，请重新检查。') : ui('无法确认安装状态，请重新检查。不会自动重试安装。')
  }
}
function poll() {
  if (!signal.aborted && stage.value === 'installing') timer = window.setTimeout(check, 3000)
}
async function check() {
  if (busy.value || signal.aborted) return
  window.clearTimeout(timer)
  busy.value = true
  message.value = ''
  try {
    status.value = localFullStatus(await request('local-full', undefined, undefined, signal), props.mode === 'host')
    if (stage.value !== 'unarmed') guide.value = false
    poll()
  } catch (e) { rejected(e) }
  finally { busy.value = false }
}
async function install() {
  if (status.value?.state !== 'ready' || busy.value || !dialog.value?.open || signal.aborted) return
  busy.value = true
  message.value = ''
  try {
    const write = request('local-full', props.csrf, { offer: status.value.offer, current_password: password.value }, signal)
    password.value = ''
    await write
    status.value = { state: 'installing' }
    dialog.value?.close()
    poll()
  } catch (e) { rejected(e) }
  finally { busy.value = false }
}
onMounted(check)
onUnmounted(() => {
  controller.abort()
  window.clearTimeout(timer)
  password.value = ''
})
</script>

<template>
  <section class="panel preferences local-full" aria-labelledby="full-title">
    <div class="pref-heading">
      <h2 id="full-title"><Package/>{{ ui('本机 Observer Full') }}</h2>
      <span role="status" class="badge" :class="{ green: stage === 'installed' || stage === 'ready' }">{{ caption }}</span>
    </div>
    <template v-if="stage === 'installed' && mode === 'host'">
      <p class="hint">{{ ui('已找到 Full 组件。Server 当前复用系统 VPN 的节点和地址，无需为 Server 再次登录。') }}</p>
    </template>
    <template v-else-if="stage === 'installed'">
      <p class="hint">{{ ui('Server 仍在使用独立节点。若 Full 尚未联网，请在维护窗口用服务器本机终端启动并登录同一 Tailnet。已联网可跳过。') }}</p>
      <p class="hint">{{ ui('按“如何切换模式”完成宿主配对与切换后，两个服务才共用一个在线节点。请保留原有授权和历史。') }}</p>
    </template>
    <p v-else-if="stage === 'existing'" class="hint">{{ ui('已检测到系统 VPN 或已有状态。可以复用现有节点。如需替换原版，请在本机备份并使用迁移向导。') }}</p>
    <p v-else-if="stage === 'unsupported'" class="hint">{{ ui('面板加装仅适用于原生 Linux x86_64 的标准 systemd 部署。容器不会修改宿主机。') }}</p>
    <p v-else-if="stage === 'installing'" class="hint">{{ ui('已受理，正在等待本机安装结果。完成前请勿重复操作。') }}</p>
    <p v-else-if="stage === 'review'" class="hint">{{ ui('请在服务器核查安装记录、授权和已有文件。保留现场，不要删除原版或重复安装。') }}</p>
    <template v-else-if="stage === 'ready' || stage === 'unarmed'">
      <p class="hint">{{ ui('为这台服务器添加系统 VPN。安装后在本机登录一次，再让 Server 复用 Full 的节点和地址。') }}</p>
      <p v-if="guide" class="hint">{{ ui('请管理员在服务器上核验同版安装包，在解压目录用 root 执行下方命令，再点“重新检查”。授权仅限本次启动，使用一次即失效。') }}</p>
      <button v-if="stage === 'ready'" class="primary" :disabled="busy" @click="message = ''; dialog?.showModal()"><Download/>{{ ui('在本机安装 Full') }}</button>
      <button v-else class="outline" :disabled="busy" :aria-expanded="guide" @click="guide = !guide"><ShieldCheck/>{{ guide ? ui('收起步骤') : ui('在本机安装 Full') }}</button>
    </template>
    <div v-if="steps" class="desktop-target">
      <label>{{ ui('本机终端命令') }}<textarea rows="2" readonly spellcheck="false" :value="steps"></textarea></label>
      <a class="text-link" :href="'data:text/plain;charset=utf-8,' + encodeURIComponent(steps + '\n')" download="observer-local-full.txt"><Download/>{{ ui('下载命令文本') }}</a>
    </div>
    <p v-if="message && !dialog?.open" class="destructive" role="alert">{{ message }}</p>
    <div class="pref-foot">
      <span>{{ ui('安装不会启动 VPN、切换节点或开启采集。') }}</span>
      <button class="text-link" :disabled="busy" @click="check"><RotateCw/>{{ ui('重新检查') }}</button>
    </div>
    <dialog ref="dialog" class="preference-dialog" aria-labelledby="local-full-confirm"
      @cancel="busy && $event.preventDefault()" @close="password = ''; if (stage === 'ready') message = ''">
      <div class="pref-heading"><h2 id="local-full-confirm">{{ ui('在本机安装 Full') }}</h2>
        <button class="icon-button" :disabled="busy" :aria-label="ui('关闭')" @click="dialog?.close()"><X/></button></div>
      <p>{{ ui('仅安装服务器管理员预置的 Full，创建专用账号和服务。保持当前 VPN 和面板连接。') }}</p>
      <form @submit.prevent="install">
        <label>{{ ui('面板管理员密码') }}<input v-model="password" type="password" autocomplete="current-password" maxlength="512" required></label>
        <div v-if="message" class="destructive" role="alert">{{ message }}</div>
        <div class="pref-actions">
          <button type="button" class="outline" :disabled="busy" @click="dialog?.close()">{{ ui('取消') }}</button>
          <button class="primary" :disabled="busy || !password">{{ ui('确认安装') }}</button>
        </div>
      </form>
    </dialog>
  </section>
</template>
