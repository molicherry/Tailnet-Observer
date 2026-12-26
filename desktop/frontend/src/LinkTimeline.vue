<script lang="ts">
const clock = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })
const minute = 60_000_000_000n
</script>

<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { utcNanos } from '../../../ui/measurement.ts'
import { minuteText, readingState, stateGroup, traceLabel, type Trace } from './quality'

const props = defineProps<{ trace: Trace; at: string; detail?: boolean; focusAt?: string }>()
const emit = defineEmits<{ pick: [at: string] }>()
const end = computed(() => utcNanos(props.trace.minutes.at(-1)?.at ?? props.at)!)
const cells = computed(() => props.trace.minutes.map((sample, index) => {
  const stop = end.value - BigInt(14 - index) * minute
  const start = stop - minute
  const range = clock.format(Number(start / 1_000_000n)) + ' – ' + clock.format(Number(stop / 1_000_000n))
  const states = sample && 'states' in sample ? sample.states : []
  const switches = sample && 'switches' in sample ? sample.switches : 0
  const paint = states.length > 1 ? states.map(stateGroup) : []
  return { range, stop, paint, switches, state: readingState(sample), description: minuteText(props.at, sample) }
}))
const bar = ref<HTMLElement>()
const switches = computed(() => cells.value.reduce((total, cell) => total + cell.switches, 0))
const selected = computed(() => {
  const pinned = props.focusAt ? utcNanos(props.focusAt) : undefined
  if (pinned !== undefined) {
    const age = end.value - pinned
    if (age >= 0n && age <= 15n * minute) return 14 - Math.min(14, Number(age / minute))
  }
  for (let i = 14; i >= 0; i--) if (cells.value[i].switches) return i
  return 14
})
function select(index: number) {
  const sample = props.trace.minutes[index]
  // Pin by timestamp so the selected observation moves with the rolling
  // window. An empty cell has no observation, so point at its midpoint.
  emit('pick', sample?.at ?? new Date(Number((cells.value[index].stop - minute / 2n) / 1_000_000n)).toISOString())
}
function move(event: KeyboardEvent) {
  const index = selected.value
  const target = { ArrowLeft: Math.max(0, index - 1), ArrowRight: Math.min(14, index + 1), Home: 0, End: 14 }[event.key]
  if (target === undefined) return
  event.preventDefault()
  select(target)
  void nextTick(() => bar.value?.querySelectorAll('button')[target].focus())
}
</script>

<template>
  <template v-if="!detail">
    <span class="trail" role="img" :aria-label="traceLabel(trace)">
      <i v-for="(cell, index) in cells" :key="index" :class="cell.state" :title="cell.range + ' · ' + cell.description"
        @click.stop="select(index)">
        <span v-for="(color, j) in cell.paint" :key="j" :data-tone="color"/>
      </i>
    </span>
    <span v-if="switches" class="switch-count" title="近 15 分钟内记录到的已知路径切换次数">{{ switches }} 次切换</span>
  </template>
  <div v-else class="timeline">
    <div class="scale"><span>15 分钟前</span><span>选择时间格查看记录</span><span>最近</span></div>
    <div class="minutes" ref="bar" role="group" aria-label="近 15 分钟路径，左右键逐格查看" @keydown="move">
      <button v-for="(cell, index) in cells" :key="index" :aria-pressed="selected === index" :tabindex="selected === index ? 0 : -1"
        :aria-label="cell.range + ' · ' + cell.description" :title="cell.range + ' · ' + cell.description" @click="select(index)">
        <i :class="cell.state"><span v-for="(color, j) in cell.paint" :key="j" :data-tone="color"/></i>
      </button>
    </div>
    <div class="minute-info"><b>{{ cells[selected].range }}</b><span>{{ cells[selected].description }}</span></div>
  </div>
</template>

<style scoped>
.trail, .minutes { display: flex; gap: 2px; }
.trail { flex: none; }
i { display: flex; height: 10px; border-radius: 2px; overflow: hidden; }
.trail i { width: 10px; }
.trail i:hover { outline: 1px solid #1d4d52; outline-offset: 1px; }
.switch-count { font-size: 11px; color: #375969; white-space: nowrap; }
i > span { flex: 1; }
i > span + span { box-shadow: inset 1px 0 #ffffff9c; }
.direct, [data-tone=direct] { background: #14826b; }
.relay, [data-tone=relay] { background: #c17c19; }
.unknown, [data-tone=unknown] { background: #7b72b6; }
.idle, [data-tone=idle] { background: #85a2b1; }
.offline, [data-tone=offline] { background: #c35b49; }
.missing { background: #ecf1f3; }
i.missing { border: 1px solid #dce6e8; }
.timeline { padding-block: 4px 12px; }
.scale, .minute-info { display: flex; align-items: baseline; gap: 4px 12px; color: var(--muted); }
.scale { justify-content: space-between; font-size: 11px; }
.minutes { margin: 3px 0 6px; }
button { background: transparent; border: 0; min-width: 0; min-height: 26px; padding: 4px 1px; flex: 1; border-radius: 4px; }
button:hover { background: #dde9e9; }
button[aria-pressed=true] { box-shadow: inset 0 0 0 1.5px #1d4d52; }
button i { width: 100%; height: 14px; }
button[aria-pressed=true] i { margin-inline: 2px; width: calc(100% - 4px); }
.minute-info { flex-wrap: wrap; line-height: 1.6; font-size: 12px; font-variant-numeric: tabular-nums; }
.minute-info b { color: #254754; }
.minute-info span { overflow-wrap: anywhere; }
</style>
