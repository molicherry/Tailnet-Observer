<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Database, RotateCw } from '@lucide/vue'
import { diskState, validReading } from './disk'
import { timeText } from './model'
import { byteText } from './quality'
import { ui } from './locale'

const props = defineProps<{ reading: unknown; busy: boolean }>()
defineEmits<{ refresh: [] }>()
const reading = computed(() => validReading(props.reading) ? props.reading : null)
const elapsed = ref(0)
let received = performance.now()
watch(reading, () => { received = performance.now(); elapsed.value = 0 })
const tick = window.setInterval(() => { elapsed.value = (performance.now() - received) / 1000 }, 2000)
onUnmounted(() => window.clearInterval(tick))
const state = computed(() => reading.value ? diskState(reading.value, elapsed.value) : 'invalid')
const badge = computed(() => ({
  invalid: ui('读数无效'), waiting: ui('等待首次采样'), failed: ui('采样失败'),
  stale: ui('读数已过期'), paused: ui('已暂停接收新批次'), limit: ui('已达主库上限'),
  backlog: ui('有页面待回写'), caughtUp: ui('采样时已回写'),
}[state.value]))
const bytes = (n: number) => byteText(String(n))
const stamp = (n: number) => timeText(new Date(n * 1000).toISOString(), true)
</script>

<template>
  <section class="panel preferences disk-panel" aria-labelledby="disk-title">
    <div class="pref-heading">
      <h2 id="disk-title"><Database/>{{ ui('监控库空间') }}</h2>
      <span role="status" class="badge" :class="state === 'caughtUp' ? 'green' : ['waiting','backlog'].includes(state) ? 'gray' : 'amber'">{{ badge }}</span>
    </div>
    <template v-if="reading?.measured_at">
      <dl class="disk-counts">
        <div>
          <dt>{{ ui('监控数据与索引') }}</dt>
          <dd>{{ bytes(reading.database_bytes - reading.reusable_bytes) }}</dd>
          <small>{{ ui('库内可复用') }} {{ bytes(reading.reusable_bytes) }}</small>
          <small v-if="reading.database_limit_mib">{{ ui('主库上限') }} {{ bytes(reading.database_limit_mib * 1048576) }}</small>
        </div>
        <div>
          <dt>{{ ui('待回写数据') }}</dt>
          <dd>{{ bytes(reading.wal_pending_bytes) }}</dd>
          <small>{{ ui('写入日志文件') }} {{ bytes(reading.wal_file_bytes) }}</small>
          <small v-if="reading.wal_threshold_mib">{{ ui('暂停阈值') }} {{ bytes(reading.wal_threshold_mib * 1048576) }}</small>
        </div>
        <div>
          <dt>{{ ui('主库与日志文件') }}</dt>
          <dd>{{ bytes(reading.main_file_bytes + reading.wal_file_bytes) }}</dd>
          <small>{{ ui('主库文件') }} {{ bytes(reading.main_file_bytes) }}</small>
          <small>{{ ui('不含备份与其他数据库') }}</small>
        </div>
      </dl>
    </template>
    <p v-if="state === 'invalid' || state === 'failed' || state === 'stale'" class="hint">{{ ui('暂时无法判断当前写入状态。请刷新读数，若持续异常请检查接收端。') }}</p>
    <p v-else-if="state === 'waiting'" class="hint">{{ ui('接收端约每 10 秒采样一次，请稍后刷新读数。') }}</p>
    <p v-else-if="state === 'paused'" class="hint disk-warning">{{ ui('待回写量已到阈值。请检查长时间运行的查询，回写恢复后会自动接收新批次。') }}</p>
    <p v-else-if="state === 'limit'" class="hint disk-warning">{{ ui('请核实主库上限与磁盘可用空间。新数据可能无法写入。') }}</p>
    <p v-else class="hint">{{ ui('已回写的空间可以复用。日志文件仍占空间时，请先查看待回写量，勿手动删除。') }}</p>
    <p v-if="reading?.last_full_at" class="hint disk-warning">{{ ui('本次运行最近一次写满') }} {{ stamp(reading.last_full_at) }} · {{ ui('请核对数据库限额和磁盘空间。') }}</p>
    <div class="pref-foot">
      <span>{{ ui('上次采样') }} {{ reading?.measured_at ? stamp(reading.measured_at) : '—' }}</span>
      <button class="outline" :disabled="busy" @click="$emit('refresh')"><RotateCw :size="15"/>{{ ui('刷新读数') }}</button>
    </div>
  </section>
</template>

<style scoped>
.disk-panel { grid-column: 1/-1 }
.disk-counts { display:grid; grid-template-columns:repeat(3,minmax(0,1fr)); margin:6px 0; padding:14px 0; border-radius:10px; background:var(--soft) }
.disk-counts div { padding:2px 20px; min-width:0; overflow-wrap:anywhere }
.disk-counts div + div { border-left:1px solid var(--line) }
.disk-counts dt { font-size:13px; font-weight:600 }
.disk-counts dd { margin:5px 0; font-weight:650; font-size:clamp(18px, 2vw, 24px); font-variant-numeric:tabular-nums }
.disk-counts small { display:block; color:var(--muted); line-height:1.65; font-size:12px }
.disk-warning { color:var(--warn,#914b19) }
.disk-panel .pref-foot { padding-top:2px }
@media(max-width:700px) {
  .disk-counts { display:block; padding:2px 14px }
  .disk-counts div { padding:12px 0; display:flex; align-items:baseline; justify-content:space-between; flex-wrap:wrap; gap:3px 10px }
  .disk-counts div + div { border:0; border-top:1px solid var(--line) }
  .disk-counts dd { margin:0 }
  .disk-counts small { width:100% }
}
</style>
