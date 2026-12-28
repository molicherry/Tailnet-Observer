<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { CircleAlert, SlidersHorizontal } from '@lucide/vue'
import { request, ApiError } from './api'
import { budgetCurrent, budgetValid, monthlyBytes, offsetLabel, quotaPercent, type RelayBudget, type RelayMonth } from './derp'
import { ui } from './locale'
import { display } from './preferences'

const props = defineProps<{ month: RelayMonth; clock: number; csrf: string; editable: boolean; stale: boolean }>()
const emit = defineEmits<{ reload: []; unauthorized: [] }>()
const controller = new AbortController()
onBeforeUnmount(() => controller.abort())

const form = ref<{ budget: RelayBudget; version: number; node: string; revision: string } | null>(null)
const sending = ref(false)
const note = ref('')
const observed = computed(() => props.month.covered_seconds > 0)
const current = computed(() => !props.stale && budgetCurrent(props.month, props.clock))
const canEdit = computed(() => current.value && props.editable)
const changed = computed(() => !!form.value && (form.value.version !== props.month.version ||
  form.value.revision !== props.month.revision || form.value.node !== props.month.node))
const offsetChoices = Array.from({ length: 105 }, (_, n) => (n - 48) * 15)
const labels = { unknown: '等待连续读数', off: '未设配额', tracking: '配额内', warning: '用量达到 70%', critical: '用量达到 90%', exceeded: '已用完配额' }
const warning = computed(() => ['warning', 'critical', 'exceeded'].includes(props.month.level))
const coverage = computed(() => {
  const elapsed = Math.min(props.clock, props.month.end) - props.month.start
  if (!observed.value || elapsed <= 0) return '—'
  const value = Math.min(100, 100 * props.month.covered_seconds / elapsed)
  return value < 0.1 ? '<0.1%' : Math.floor(value * 10) / 10 + '%'
})
function dateStamp(seconds: number) {
  const at = new Date((seconds + props.month.budget.offset_minutes * 60) * 1000)
  return at.toLocaleDateString(display.locale === 'en' ? 'en-GB' : 'zh-CN', { month: 'short', day: 'numeric', timeZone: 'UTC' })
}
function edit() {
  if (!canEdit.value || sending.value) return
  const { node, revision, version, budget } = props.month
  form.value = { node, revision, version, budget: { ...budget } }
  note.value = ''
}
async function save() {
  if (!form.value || !canEdit.value || sending.value || changed.value || !budgetValid(form.value.budget)) return
  sending.value = true
  note.value = ''
  try {
    await request<void>('derp-usage', props.csrf, form.value, controller.signal)
    if (controller.signal.aborted) return
    form.value = null
    note.value = '用量设置已保存'
    emit('reload')
  } catch (e) {
    if (controller.signal.aborted) return
    if (e instanceof ApiError && [401, 403].includes(e.status)) { emit('unauthorized'); return }
    note.value = e instanceof ApiError && e.status === 409 ? '读数或设置已变化，请重新打开设置。' : '保存未确认，请刷新并核对设置。'
    emit('reload')
  } finally { sending.value = false }
}
</script>

<template>
  <section class="relay-meter" :class="[{ 'meter-stale': !current }, 'meter-' + month.level]">
    <div class="meter-heading">
      <h3>{{ ui('本期转发用量') }}</h3>
      <span class="meter-level"><CircleAlert v-if="current && warning" :size="14"/>{{ current ? ui(labels[month.level]) : ui('上次记录') }}</span>
      <button v-if="canEdit && !form" type="button" class="meter-edit" @click="edit"><SlidersHorizontal :size="14"/>{{ ui('设置配额') }}</button>
    </div>
    <div class="meter-amount">
      <strong>{{ observed ? monthlyBytes(month.counted_bytes) : '—' }}</strong>
      <span v-if="month.budget.limit_gib">/ {{ month.budget.limit_gib }} GiB</span>
      <b v-if="observed && month.budget.limit_gib">{{ quotaPercent(month) }}</b>
    </div>
    <progress v-if="observed && month.budget.limit_gib" max="100" :value="month.percent" :aria-label="ui('配额使用比例')"/>
    <p>{{ dateStamp(month.start) }} – {{ dateStamp(month.end - 1) }} · {{ offsetLabel(month.budget.offset_minutes) }} · {{ ui(month.budget.direction === 'out' ? '仅转发' : '接收与转发') }}</p>
    <div class="meter-caption">
      <span>{{ ui('时段覆盖') }} {{ coverage }}</span>
      <span v-if="month.gaps">{{ ui('缺口') }} {{ month.gaps }}</span>
      <span v-if="month.resets">{{ ui('重置') }} {{ month.resets }}</span>
    </div>
    <p v-if="!observed">{{ ui('尚无连续读数，暂时无法计算本期用量。') }}</p>
    <p v-else-if="month.budget.limit_gib">{{ ui('仅计已覆盖的时段，实际用量可能更高。') }}</p>
    <form v-if="form" class="meter-fields" @submit.prevent="save">
      <label>{{ ui('周期配额（GiB）') }}<input v-model.number="form.budget.limit_gib" type="number" min="0" max="1048576" step="1" required :disabled="sending"/></label>
      <label>{{ ui('统计方向') }}<select v-model="form.budget.direction" :disabled="sending">
        <option value="out">{{ ui('仅转发') }}</option><option value="both">{{ ui('接收与转发') }}</option>
      </select></label>
      <label>{{ ui('每月起算日') }}<input v-model.number="form.budget.cycle_day" type="number" min="1" max="31" step="1" required :disabled="sending"/></label>
      <label>{{ ui('计费时区') }}<select v-model.number="form.budget.offset_minutes" :disabled="sending">
        <option v-for="tz in offsetChoices" :key="tz" :value="tz">{{ offsetLabel(tz) }}</option>
      </select></label>
      <p>{{ ui('填 0 关闭提醒。用量达到 70%、90% 和 100% 时在此提示，不会停止转发。短月按月末起算。') }}</p>
      <p v-if="changed || !canEdit" class="meter-conflict">{{ ui('读数或设置已变化，请重新打开设置。') }}</p>
      <div>
        <button type="button" class="outline" :disabled="sending" @click="form = null; note = ''">{{ ui('取消') }}</button>
        <button class="primary" :disabled="!canEdit || sending || changed || !budgetValid(form.budget)">{{ ui('保存配额') }}</button>
      </div>
    </form>
    <p v-if="note && !changed" role="status">{{ ui(note) }}</p>
  </section>
</template>

<style scoped>
.relay-meter {
  --accent: var(--green);
  margin-block: 16px; padding-block: 16px; border-block: 1px solid var(--line);
  display: grid; gap: 7px; min-width: 0; overflow-wrap: anywhere;
}
.meter-warning { --accent: var(--warn) }
.meter-critical, .meter-exceeded { --accent: var(--danger) }
.meter-stale, .meter-off, .meter-unknown { --accent: var(--muted) }
.meter-heading, .meter-caption, .meter-amount, .meter-edit, .meter-level, .meter-fields div {
  display: flex; align-items: center; flex-wrap: wrap; gap: 5px 10px;
}
.meter-heading h3 { font-size: 14px; font-weight: 620; margin: 0 }
.meter-level { font-size: 12px; color: var(--accent); gap: 4px; font-weight: 600 }
.meter-edit { background: none; border: none; gap: 5px; font-size: 13px; color: var(--green); padding: 6px 0; margin-left: auto; cursor: pointer }
.meter-amount, .meter-caption, .meter-fields label { color: var(--muted); font-size: 13px }
.meter-amount { align-items: baseline; gap: 6px }
.meter-amount strong { font-size: 21px; font-weight: 625; color: var(--ink); letter-spacing: -.4px }
.meter-amount b { margin-left: auto; color: var(--accent) }
progress { border: none; appearance: none; border-radius: 4px; width: 100%; height: 6px; overflow: hidden; background: var(--line); margin-bottom: 4px; accent-color: var(--accent) }
progress::-webkit-progress-bar { background: var(--line) }
progress::-webkit-progress-value { background: var(--accent) }
progress::-moz-progress-bar { background: var(--accent) }
.meter-caption { gap: 6px 14px }
.meter-fields { display: grid; grid-template-columns: repeat(auto-fit,minmax(min(100%, 145px), 1fr)); gap: 10px; margin-top: 6px; border-radius: 12px; padding: 14px; background: var(--soft) }
.meter-fields label { display: grid; gap: 5px; min-width: 0 }
.meter-fields input, .meter-fields select { font: inherit; background: var(--surface); color: var(--ink); box-sizing: border-box; border-radius: 8px; padding: 7px 9px; min-height: 36px; border: 1px solid var(--line); width: 100%; min-width: 0 }
.meter-fields div, .meter-fields p { grid-column: 1/-1 }
.meter-fields div { justify-content: end }
.relay-meter .meter-conflict { color: var(--warn) }
</style>
