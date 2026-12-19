<script setup lang="ts">
import { computed } from 'vue'
import { Activity } from '@lucide/vue'
import { outcomes, triggers, rttText, type Probe } from './history'
import { paths, timeText } from './model'

const props = defineProps<{ samples: Probe[]; limited?: boolean }>()
const recent = computed(() => [...props.samples].reverse())
const measured = computed(() => recent.value.filter(p => p.outcome === 'received'))
const timeouts = computed(() => recent.value.filter(p => p.outcome === 'timeout').length)
</script>

<template>
  <section class="probe-history" aria-label="主动延迟测量">
    <header>
      <h3><Activity/>主动延迟测量</h3>
      <span>Tailscale Disco Ping</span>
    </header>
    <p v-if="!recent.length" class="hint">此时段没有主动测量记录。无法据此判断对端是否在线。</p>
    <template v-else>
      <div class="summary">
        <div>最近一次有效 RTT<strong>{{ rttText(measured[0]?.rtt_ms ?? null) }}</strong>
          <time v-if="measured.length" :datetime="measured[0].at">{{ timeText(measured[0].at, true) }}</time>
        </div>
        <div>收到回应<strong>{{ measured.length }} 次</strong></div>
        <div>超时<strong>{{ timeouts }} 次</strong></div>
      </div>
      <p class="hint">测量可能维持 NAT 映射或改变选路。这里的路径只对应本次回应，超时不计入延迟。</p>
      <details>
        <summary>{{ limited ? '最近 ' : '共 ' }}{{ recent.length }} 条尝试记录</summary>
        <ol>
          <li v-for="(p, index) in recent" :key="index">
            <div>
              <time :datetime="p.at">{{ timeText(p.at, true) }}</time>
              <span>{{ triggers[p.trigger] }} · 第 {{ p.attempt }} 次尝试</span>
            </div>
            <div class="right">
              <b :class="{ muted: p.rtt_ms === null }">{{ p.rtt_ms === null ? outcomes[p.outcome] : rttText(p.rtt_ms) }}</b>
              <span>{{ paths[p.path].label }} · 过去一小时已用 {{ p.hourly_session }}/12 次诊断</span>
            </div>
          </li>
        </ol>
      </details>
    </template>
  </section>
</template>

<style scoped>
.probe-history { border-top: 1px solid var(--line); padding-block: 20px 12px; font-size: 13px; font-variant-numeric: tabular-nums }
header, h3, li { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap }
h3 { font-size: 15px; margin: 0 }
svg { width: 17px; color: var(--deep) }
.summary { display: grid; grid-template-columns: 2fr 1fr 1fr; gap: 12px; border-radius: 10px; padding: 14px 16px; background: var(--soft); margin-block: 14px 10px }
strong, b { display: block; color: var(--deep) }
strong { font-size: 19px; margin-block: 5px }
span, time, .summary, .muted { color: var(--muted); font-size: 12px }
time { display: block }
details { margin-top: 14px }
summary { cursor: pointer; font-weight: 600; color: var(--deep) }
ol { padding: 0; max-height: 290px; overflow: auto; margin-top: 12px }
li { padding-block: 10px; border-top: 1px solid var(--line) }
.right { text-align: right }
@media(max-width: 600px) {
  .summary { grid-template-columns: 1fr 1fr }
  .summary > :first-child { grid-column: 1 / -1 }
  li { display: grid }
  .right { text-align: left }
}
</style>
