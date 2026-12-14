<script setup lang="ts">
import { computed, ref } from 'vue'
import { ChevronLeft, ChevronRight } from '@lucide/vue'
import { columns, duration, hour, minute, type HistoryReport } from './history'
import { timeText } from './model'

const props = defineProps<{ report: HistoryReport }>()
const hourly = ref(true)
const index = ref<number | null>(null)
const buttons = ref<HTMLDivElement>()
const step = computed(() => hourly.value ? hour : minute)
const bars = computed(() => columns(hourly.value ? props.report.hours_ms : props.report.minutes_ms,
  Date.parse(props.report.end), step.value))
const current = computed(() => index.value ?? bars.value.length - 1)
const selected = computed(() => bars.value[current.value])
const ticks = computed(() => Array.from({ length: 5 }, (_, i) =>
  clock(Date.parse(props.report.end) - step.value * bars.value.length * (4 - i) / 4).slice(0, 5)))
function clock(ms: number) {
  return timeText(new Date(ms).toISOString())
}
function description(i: number) {
  const b = bars.value[i]
  return clock(b.start) + ' 至 ' + clock(b.end) + '，' +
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
      <strong>路径时长分布</strong>
      <div class="trend-range" role="group" aria-label="趋势时间范围">
        <button :aria-pressed="hourly" @click="toggle(true)">24 小时</button>
        <button :aria-pressed="!hourly" @click="toggle(false)">最近 1 小时</button>
      </div>
    </div>
    <div class="trend-layout">
      <div class="trend-axis" aria-hidden="true">
        <span>{{ hourly ? '60 分' : '60 秒' }}</span>
        <span>{{ hourly ? '30 分' : '30 秒' }}</span>
        <span>0</span>
      </div>
      <div>
        <div class="trend-bars" ref="buttons" role="group" :aria-label="hourly ? '逐小时路径时长' : '逐分钟路径时长'">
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
        <button class="icon-button" aria-label="上一个时段" :disabled="current === 0" @click="select(current - 1)"><ChevronLeft/></button>
        <strong>{{ clock(selected.start) }} – {{ clock(selected.end) }}</strong>
        <button class="icon-button" aria-label="下一个时段" :disabled="current === bars.length - 1" @click="select(current + 1)"><ChevronRight/></button>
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
