<script setup lang="ts">
import { ui } from './locale'
import { computed, ref } from 'vue'
import { ChevronLeft, ChevronRight } from '@lucide/vue'
import { columns, duration, hour, minute, type HistoryReport } from './history'
import { timeText } from './model'

const props = defineProps<{ report: HistoryReport }>()
const hourly = ref(true)
const index = ref<number | null>(null)
const buttons = ref<HTMLDivElement>()
const step = computed(() => hourly.value ? hour : minute)
const offset = ref(0)
const end = computed(() => Date.parse(props.report.end) - (hourly.value ? offset.value * 24 * hour : 0))
const bars = computed(() => {
  const to = props.report.hours_ms.length - offset.value * 24
  return columns(hourly.value ? props.report.hours_ms.slice(Math.max(0, to - 24), to) : props.report.minutes_ms, end.value, step.value)
})
function move(delta: number) {
  offset.value += delta
  index.value = null
}
const current = computed(() => index.value ?? bars.value.length - 1)
const selected = computed(() => bars.value[current.value])
const ticks = computed(() => Array.from({ length: 5 }, (_, i) =>
  clock(end.value - step.value * bars.value.length * (4 - i) / 4).slice(0, 5)))
function clock(ms: number) {
  return timeText(new Date(ms).toISOString())
}
function description(i: number) {
  const b = bars.value[i]
  return clock(b.start) + ui(' 至 ') + clock(b.end) + '，' +
    b.segments.map(s => s.label + ' ' + duration(s.value)).join('，')
}
function toggle(byHour: boolean) {
  hourly.value = byHour
  index.value = null
}
function select(i: number, focus = false) {
  const n = Math.max(0, Math.min(bars.value.length - 1, i))
  index.value = n
  if (focus) buttons.value?.querySelectorAll('button')[n]?.focus({ preventScroll: true })
}
</script>

<template>
  <div class="trend">
    <div class="trend-head">
      <strong>{{ ui('路径时长分布') }}</strong>
      <div class="trend-range" role="group" :aria-label="ui('趋势时间范围')">
        <button :aria-pressed="hourly" @click="toggle(true)">{{ report.hours_ms.length === 24 ? ui('24 小时') : ui('逐小时') }}</button>
        <button v-if="report.minutes_ms.length" :aria-pressed="!hourly" @click="toggle(false)">{{ ui('最近 1 小时') }}</button>
      </div>
    </div>
    <div v-if="hourly && report.hours_ms.length > 24" class="trend-nav chart-days">
      <button class="icon-button" :aria-label="ui('前一天')" :disabled="(offset + 1) * 24 >= report.hours_ms.length" @click="move(1)"><ChevronLeft/></button>
      <span>{{ timeText(new Date(bars[0].start).toISOString(), true) }} – {{ timeText(new Date(end).toISOString(), true) }}</span>
      <button class="icon-button" :aria-label="ui('后一天')" :disabled="!offset" @click="move(-1)"><ChevronRight/></button>
    </div>
    <div class="trend-layout">
      <div class="trend-axis" aria-hidden="true">
        <span>{{ hourly ? ui('60 分') : ui('60 秒') }}</span>
        <span>{{ hourly ? ui('30 分') : ui('30 秒') }}</span>
        <span>0</span>
      </div>
      <div>
        <div class="trend-bars" ref="buttons" role="group" :aria-label="hourly ? ui('逐小时路径时长') : ui('逐分钟路径时长')">
          <button v-for="(bar, i) in bars" :key="i" type="button" :aria-label="description(i)"
            :aria-pressed="i === current" :tabindex="i === current ? 0 : -1"
            @pointerenter="e => { if (e.pointerType === 'mouse') select(i) }"
            @focus="select(i)" @click="select(i)"
            @keydown.left.prevent="select(i - 1, true)" @keydown.right.prevent="select(i + 1, true)"
            @keydown.home.prevent="select(0, true)" @keydown.end.prevent="select(bars.length - 1, true)">
            <svg viewBox="0 0 10 100" preserveAspectRatio="none" aria-hidden="true">
              <rect v-for="s in bar.segments" :key="s.key" :fill="s.color" x="0" width="10" :y="s.y" :height="s.height"/>
            </svg>
          </button>
        </div>
        <div class="trend-ticks" aria-hidden="true"><span v-for="(tick, i) in ticks" :key="i">{{ tick }}</span></div>
      </div>
    </div>
    <div class="trend-focus">
      <div class="trend-nav">
        <button class="icon-button" :aria-label="ui('上一个时段')" :disabled="current === 0" @click="select(current - 1)"><ChevronLeft/></button>
        <strong>{{ clock(selected.start) }} – {{ clock(selected.end) }}</strong>
        <button class="icon-button" :aria-label="ui('下一个时段')" :disabled="current === bars.length - 1" @click="select(current + 1)"><ChevronRight/></button>
      </div>
      <div class="trend-values" role="status">
        <span v-for="s in selected.segments" :key="s.key">
          <svg width="10" height="10" aria-hidden="true"><circle cx="5" cy="5" r="4" :fill="s.color"/></svg>
          {{ s.label }} <b>{{ duration(s.value) }}</b>
        </span>
      </div>
    </div>
  </div>
</template>
