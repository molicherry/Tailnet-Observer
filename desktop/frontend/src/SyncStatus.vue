<script setup lang="ts">
import { ChevronRight, Clock3, Fingerprint, Radio, Server } from '@lucide/vue'
import type { syncView, SyncAction } from './sync'

defineProps<{ sync: NonNullable<ReturnType<typeof syncView>>; busy: boolean }>()
defineEmits<{ choose: [action: SyncAction] }>()

function note(action: SyncAction) {
  switch (action) {
    case 'background-server': return '在本机管理员窗口查看已保存的地址。'
    case 'background-switch': return '暂停当前同步，向所选服务器申请开机同步。原授权由管理员核对后处理。'
    case 'background-remove': return '移除后将停用原设置，未发送的数据不再使用。服务器上的历史会保留。'
    case 'background-enable': return '随 Windows 启动，需要本机管理员确认和服务器批准。'
    case 'background-pause': return '暂停发送并关闭开机同步，服务器上的申请需由管理员处理。'
    case 'monitor-start': return '使用当前 Windows 账号的独立设置。退出客户端后会暂停。'
    case 'monitor-stop': return '停止等待，不会撤销已提交的申请。'
    case 'monitor-startup-on':
    case 'monitor-startup-off': return '仅适用于当前 Windows 账号及已核对的服务器。'
    case 'monitor-configure': return '适用于未找到服务器或使用 HTTPS 的情况。退出客户端后会暂停。'
  }
  return ''
}
</script>

<template>
  <div class="sync-summary">
    <div class="sync-heading">
      <div class="sync-copy">
        <h3><Radio/>同步监控数据
          <span class="tag" aria-live="polite" aria-atomic="true" :class="{ good: sync.recent, waiting: sync.waiting }">{{ sync.status }}</span>
        </h3>
        <p id="sync-action-hint">{{ sync.info }}</p>
      </div>
      <template v-if="sync.primary">
        <button v-if="sync.primary.checked !== undefined" :key="sync.primary.action"
          class="sync-toggle" type="button" role="switch" aria-label="同步监控数据"
          aria-describedby="sync-action-hint sync-behavior" :aria-checked="sync.primary.checked"
          :disabled="busy" @click="$emit('choose', sync.primary.action)">
          <span aria-hidden="true"/>{{ sync.primary.label }}
        </button>
        <button v-else class="primary" :disabled="busy" aria-describedby="sync-action-hint"
          @click="$emit('choose', sync.primary.action)">
          <Fingerprint v-if="sync.waiting"/>{{ sync.primary.label }}
        </button>
      </template>
    </div>
    <p id="sync-behavior" v-show="sync.behavior" class="sync-behavior">{{ sync.behavior }}</p>
    <div v-if="sync.receipt || sync.server && sync.server !== '未确认' || sync.delay" class="receipt-strip">
      <div v-if="sync.receipt"><Clock3/>上次收到服务器确认 <strong>{{ sync.receipt }}</strong></div>
      <div v-if="sync.server && sync.server !== '未确认'"><Server/>服务端版本 <strong>{{ sync.server }}</strong></div>
      <div v-if="sync.delay">重试间隔 <strong>{{ sync.delay }} 秒</strong></div>
    </div>
    <p v-if="sync.firstUse" class="sync-privacy">仅同步设备、连接路径、流量统计和连接质量。不同步文件或通信内容。</p>
    <details v-if="sync.options.length" class="sync-options">
      <summary><span><ChevronRight/>同步设置</span></summary>
      <div v-for="choice in sync.options" :key="choice.action" class="sync-option">
        <template v-if="choice.action.startsWith('monitor-startup-')">
          <div><strong>{{ choice.label }}</strong><p :id="choice.action">{{ note(choice.action) }}</p></div>
          <button role="switch" :aria-label="choice.label" :aria-checked="choice.checked"
            :aria-describedby="choice.action" :disabled="busy" @click="$emit('choose', choice.action)">
            <span aria-hidden="true"/>{{ choice.checked ? '开启' : '关闭' }}
          </button>
        </template>
        <template v-else>
          <p :id="choice.action">{{ note(choice.action) }}</p>
          <button :disabled="busy" :aria-describedby="choice.action"
            :class="{ logout: choice.action === 'background-remove' }" @click="$emit('choose', choice.action)">{{ choice.label }}</button>
        </template>
      </div>
    </details>
  </div>
</template>

<style scoped>
.sync-heading,.sync-option { display:flex; flex-wrap:wrap; align-items:center; justify-content:space-between; gap:12px 24px }
.sync-copy,.sync-option > div,.sync-option > p { flex:1 1 300px; min-width:0 }
.sync-heading button,.sync-option button { flex-shrink:0; margin-left:auto }
.sync-copy h3 { display:flex; align-items:center; flex-wrap:wrap; gap:8px }
.sync-summary .sync-behavior { color:var(--teal); margin-top:4px }
.sync-summary .sync-privacy { font-size:12px; color:var(--muted); margin-top:14px }
.sync-summary .sync-toggle { padding:6px 8px; font-size:14px; gap:10px; color:var(--teal); font-weight:600 }
.sync-summary .sync-toggle[aria-checked=false] span { background:#617886 }
.sync-options { margin-top:18px; border-top:1px solid var(--stroke); padding-top:10px }
.sync-options summary { width:fit-content; padding:4px 0; color:var(--teal); font-weight:550 }
.sync-option { padding:14px 0 0; font-size:13px }
.sync-option + .sync-option { margin-top:14px; border-top:1px solid var(--stroke) }
.sync-option p { margin:0; line-height:1.6 }
.sync-option strong + p { margin-top:4px }
.sync-option button { font-size:13px }
@media (max-width:520px) {
  .sync-heading,.sync-option { gap:8px }
  .sync-heading button,.sync-option button { margin-left:0 }
}
</style>
