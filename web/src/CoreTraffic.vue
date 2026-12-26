<script setup lang="ts">
import { ui } from './locale'
import { computed } from 'vue'
import { ArrowDownLeft, ArrowRight, ArrowUpRight, Route } from '@lucide/vue'
import { changes, countText, duration, type Traffic } from './history'
import { pathLabel, paths, timeText } from './model'
import { display } from './preferences'
import PassiveQuality from '../../ui/PassiveQuality.vue'

const props = defineProps<{ traffic: Traffic; monitor: boolean; mode: string }>()
const recent = computed(() => [...props.traffic.events].reverse())
</script>

<template>
  <section v-if="traffic.passive" class="passive-history" :aria-label="ui('被动连接质量')">
    <header>
      <h3>{{ ui('被动连接质量') }}</h3>
      <span class="caption">{{ traffic.passive.intervals }} {{ ui('个区间有样本') }}</span>
    </header>
    <PassiveQuality :data="traffic.passive" detail :english="display.locale === 'en'"/>
    <p class="hint">{{ ui('入站是对端到采集端。估算取隧道序号缺口占比，包含保活，迟到和发送端丢弃也可能造成缺口。不能据此判断业务丢包。') }}</p>
    <p class="hint">{{ ui('RTT 来自已有心跳。抖动按同段相邻 RTT 的绝对差取平均。缺少有效样本时显示横线。') }}</p>
  </section>
  <section class="core-traffic" :aria-label="ui('分路径加密流量')">
    <header>
      <h3><Route/>{{ ui('分路径加密流量') }}</h3>
      <span class="caption">{{ mode }} · {{ monitor ? ui('含监控流量') : ui('本机视角') }}</span>
    </header>
    <p class="hint" v-if="traffic.intervals">{{ ui('连续计数覆盖') }} {{ duration(traffic.covered_ms) }}{{ ui('，共') }} {{ traffic.intervals }} {{ ui('个区间。收发方向以采集端为准。') }}</p>
    <div v-if="traffic.intervals" class="traffic-rows" role="table" :aria-label="ui('收发字节数与数据包数')">
      <div class="traffic-head" role="row">
        <span role="columnheader">{{ ui('实际路径') }}</span>
        <span role="columnheader"><ArrowUpRight/>{{ ui('发送') }}</span>
        <span role="columnheader"><ArrowDownLeft/>{{ ui('接收') }}</span>
      </div>
      <div class="traffic-row" role="row" v-for="p in traffic.paths" :key="p.path">
        <span role="rowheader"><span :class="['badge', paths[p.path].tone]">{{ paths[p.path].label }}</span></span>
        <span role="cell"><small>{{ ui('发送') }}</small>{{ countText(p.tx_bytes) }} B<em>{{ countText(p.tx_packets) }} {{ ui('包') }}</em></span>
        <span role="cell"><small>{{ ui('接收') }}</small>{{ countText(p.rx_bytes) }} B<em>{{ countText(p.rx_packets) }} {{ ui('包') }}</em></span>
      </div>
    </div>
    <p v-else class="no-core">{{ ui('流量未知。需要同一核心的两个连续计数样本。') }}</p>
    <p v-if="traffic.breaks" class="core-warning">{{ traffic.breaks }} {{ ui('个区间缺少连续计数，已排除。其中') }} {{ traffic.resets }} {{ ui('个区间出现计数回退或溢出。') }}</p>
    <p class="hint">{{ ui('按加密数据包分别累计，可能包含控制流量和多路径重复发送。首个累计值不计入窗口。') }}</p>
    <details class="core-events">
      <summary>{{ ui('核心选路事件 ·') }} {{ recent.length }} {{ ui('条') }}{{ traffic.events_limited ? ui('（仅列最近记录）') : '' }}</summary>
      <p class="hint">{{ ui('记录核心选路变化的时间。切换原因未知，事件数与采样间的变化次数可能不同。') }}</p>
      <p v-if="!recent.length" class="hint">{{ ui('本窗口没有可见的选路事件。') }}</p>
      <ol v-else>
        <li v-for="(item, i) in recent" :key="i">
          <time :datetime="item.at">{{ timeText(item.at, true) }}</time>
          <b>{{ changes[item.event] }}</b>
          <span>{{ pathLabel(item.previous, item.previous_relay) }} <ArrowRight/> {{ pathLabel(item.current, item.current_relay) }}</span>
        </li>
      </ol>
    </details>
    <p v-if="traffic.event_gaps" class="core-warning">{{ ui('有') }} {{ traffic.event_gaps }} {{ ui('帧标记事件缺口，部分选路变化可能缺失。') }}</p>
  </section>
</template>

<style scoped>
.passive-history { border-block-start: 1px solid var(--line); padding: 18px 0; }
.passive-history header { gap: 8px; margin-bottom: 12px; flex-wrap: wrap; }
.passive-history .hint { margin: 10px 0 0; line-height: 1.55; }
.core-traffic { padding-block: 20px 12px; border-top: 1px solid var(--line); font-size: 13px }
header, h3, .traffic-head span, li, li span { display: flex; align-items: center; gap: 7px }
header, li { flex-wrap: wrap; gap: 8px 16px }
header { justify-content: space-between }
svg.lucide { width: 16px; height: 16px; color: var(--green) }
h3 { font-size: 15px }
p { margin-top: 8px; line-height: 1.65 }
.traffic-rows { border-radius: 11px; border: 1px solid var(--line); margin: 14px 0 10px; font-variant-numeric: tabular-nums }
.traffic-rows > div { display: grid; grid-template-columns: minmax(103px, .7fr) repeat(2,minmax(0,1fr)); gap: 6px; padding: 12px 16px; align-items: center }
.traffic-head { color: var(--muted); background: var(--soft); border-radius: 11px 11px 0 0 }
.traffic-head span:not(:first-child) { justify-content: flex-end }
.traffic-row { border-top: 1px solid var(--line) }
.traffic-row > [role=cell] { text-align: right; overflow-wrap: anywhere; font-weight: 550 }
em, small, time { color: var(--muted); font-size: 12px; font-weight: 400; font-style: normal }
em { display: block; margin-top: 4px }
small { display: none }
.core-warning { color: var(--warn) }
.no-core { background: var(--soft); padding: 14px; border-radius: 8px }
.core-events { margin-top: 16px }
summary { cursor: pointer; color: var(--ink); font-weight: 600 }
ol { padding: 0; max-height: 290px; overflow: auto; margin-top: 12px }
li { padding: 10px 0; border-top: 1px solid var(--line) }
@media(max-width: 680px) {
  .traffic-rows > .traffic-head { display: none }
  .traffic-rows > div { grid-template-columns: minmax(0,1fr); padding: 12px }
  .traffic-row:nth-child(2) { border-top: none }
  .traffic-row > [role=cell] { display: grid; grid-template-columns: 38px minmax(0,1fr); gap: 3px }
  small { display: block; text-align: left }
  em { grid-column: 2; margin-top: 0 }
}
</style>
