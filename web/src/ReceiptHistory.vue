<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { History, RefreshCw } from '@lucide/vue'
import { ApiError, request, sourceRoute } from './api'
import { ui } from './locale'
import { timeText, type Source } from './model'
import { type DeliveryWindow, relationLabel, validReceipts } from './receipts'

const props = defineProps<{ source: Source }>()
const emit = defineEmits<{ unauthorized: [] }>()
const result = shallowRef<DeliveryWindow>()
const warning = ref('')
const pending = ref(false)
let controller: AbortController | undefined
function stamp(instant: string) {
  // Replay can deliver several samples in one wall-clock second.
  const fraction = instant.slice(20, -1).padEnd(3, '0').slice(0, 3)
  return timeText(instant, true) + '.' + fraction
}
function clear() {
  controller?.abort()
  controller = undefined
  pending.value = false
  result.value = undefined
  warning.value = ''
}
watch(() => [props.source.agent_id, props.source.instance_id, props.source.node_id,
  props.source.primary, props.source.mode, props.source.registered], (next, previous) => {
  if (next.some((value, i) => value !== previous[i])) clear()
}, { flush: 'sync' })
onBeforeUnmount(clear)

async function load() {
  if (pending.value) return
  clear()
  const current = new AbortController()
  controller = current
  pending.value = true
  try {
    const path = sourceRoute(props.source.primary ? '' : props.source.agent_id, 'receipts')
    const view = await request<unknown>(path, undefined, undefined, current.signal)
    if (current.signal.aborted) return
    if (!validReceipts(view)) throw new ApiError(502)
    result.value = view
  } catch (error) {
    if (current.signal.aborted) return
    if (error instanceof ApiError && error.status === 401) return emit('unauthorized')
    warning.value = error instanceof ApiError && error.status === 429
      ? '查询次数过多，请稍后再试。' : '无法读取采样记录，请检查采集授权及服务端版本。'
  } finally {
    if (controller === current) {
      pending.value = false
      controller = undefined
    }
  }
}
</script>

<template>
  <div class="receipts">
    <div class="receipt-actions">
      <button class="text-link" type="button" :disabled="pending" @click="load">
        <RefreshCw v-if="result" aria-hidden="true"/><History v-else aria-hidden="true"/>
        {{ pending ? ui('正在读取采样记录…') : result ? ui('更新采样记录') : ui('最近四次采样') }}
      </button>
      <span v-if="result">{{ ui('上次查询') }} <time :datetime="result.server_time">{{ timeText(result.server_time, true) }}</time></span>
    </div>
    <p v-if="warning" role="alert">{{ ui(warning) }}</p>
    <template v-else-if="result">
      <p v-if="!result.samples.length" role="status">{{ ui('近 7 天暂无保留的采样记录。') }}</p>
      <template v-else>
        <table :aria-label="ui('最近四次采样')">
          <thead><tr>
            <th scope="col">{{ ui('采样时间') }}</th>
            <th scope="col">{{ ui('服务端接收') }}</th>
            <th scope="col">{{ ui('与上一条相比') }}</th>
          </tr></thead>
          <tbody><tr v-for="(p, index) in result.samples" :key="index">
            <td><span class="receipt-label">{{ ui('采样时间') }}</span><time :datetime="p.sampled_at">{{ stamp(p.sampled_at) }}</time></td>
            <td><span class="receipt-label">{{ ui('服务端接收') }}</span><time :datetime="p.received_at">{{ stamp(p.received_at) }}</time></td>
            <td><span class="receipt-label">{{ ui('与上一条相比') }}</span><span>{{ ui(relationLabel[p.relation]) }}</span></td>
          </tr></tbody>
        </table>
        <p>{{ ui('近 7 天最多显示 4 个已保存快照，按采样时间排列。两端时间都在推进也可能是补传，采集会话变化不代表 VPN 重启。') }}</p>
      </template>
    </template>
  </div>
</template>

<style scoped>
.receipts { padding-top: 10px; border-top: 1px solid var(--line); margin-top: 12px; min-width: 0 }
.receipt-actions { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 16px }
.receipt-actions button { font-size: 13px; display: inline-flex; gap: 6px; align-items: center }
.receipt-actions svg { width: 15px; height: 15px }
.receipts table { width: 100%; table-layout: fixed; border-collapse: collapse; margin-top: 6px; font-variant-numeric: tabular-nums }
.receipts th, .receipts td { text-align: start; overflow-wrap: anywhere; white-space: normal; padding: 6px 5px 6px 0 }
.receipts td { border-top: 1px solid var(--line); color: var(--ink) }
.receipts p { margin: 6px 0 0 }
.receipts [role=alert] { color: var(--warn) }
.receipt-label { display: none }
@media (max-width: 680px) {
  .receipts table tr { padding: 10px 0; gap: 5px; border-color: var(--line); grid-template-columns: minmax(0, 1fr) }
  .receipts table td { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 1px 6px; padding: 0; border: none }
  .receipt-label { display: inline; color: var(--muted) }
  .receipts table td > :last-child { margin-inline-start: auto; text-align: end }
}
</style>
