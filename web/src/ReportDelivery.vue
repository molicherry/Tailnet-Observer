<script setup lang="ts">
import { computed, ref } from 'vue'
import ReceiptHistory from './ReceiptHistory.vue'
import { ChevronRight } from '@lucide/vue'
import { ui } from './locale'
import { deliveryEvidence, timeText, type Source } from './model'
import { display } from './preferences'

const props = defineProps<{ source: Source, now: number }>()
const emit = defineEmits<{ unauthorized: [] }>()
const opened = ref(false)
function onToggle(event: Event) {
  opened.value = (event.currentTarget as HTMLDetailsElement).open
}
const detail = computed(() => deliveryEvidence(props.source, props.now))
const count = (value: number) => value.toLocaleString(display.locale)
function duration(ms?: number, signed = false) {
  if (ms === undefined) return ui('未提供')
  const n = Math.abs(ms)
  const scale = n >= 3600000 ? 3600000 : n >= 1000 ? 1000 : 1
  const unit = scale === 1 ? ui('毫秒') : scale === 1000 ? ui('秒') : ui('小时')
  const number = (n / scale).toLocaleString(display.locale, n > 0 && n < 0.1
    ? { maximumSignificantDigits: 2 } : { maximumFractionDigits: scale === 1 ? 1 : 3 })
  return (ms < 0 ? '−' : signed && ms > 0 ? '+' : '') + number + ' ' + unit
}
</script>

<template>
  <details v-if="detail" class="delivery" @toggle="onToggle">
    <summary>
      <span class="delivery-title"><ChevronRight aria-hidden="true"/>{{ detail.stale ? ui('上次上报详情') : ui('上报详情') }}</span>
      <span class="delivery-preview">{{ ui('服务端接收') }} <time :datetime="detail.received">{{ timeText(detail.received, true) }}</time></span>
      <span v-if="detail.queue" class="delivery-preview" :class="{ attention: detail.queue.pending > 0 && !detail.stale }">
        {{ ui('发送时待发') }} <b>{{ count(detail.queue.pending) }}</b>
      </span>
    </summary>
    <div class="delivery-body">
      <dl class="delivery-dates">
        <div><dt>{{ ui('采样时间') }}</dt><dd>{{ timeText(detail.sample, true) }}</dd></div>
        <div><dt>{{ ui('服务端接收') }}</dt><dd>{{ timeText(detail.received, true) }}</dd></div>
        <div><dt>{{ ui('采样时缓存') }}</dt><dd>{{ detail.cache }}</dd></div>
      </dl>
      <dl class="delivery-time">
        <div><dt>{{ ui('表观送达滞后') }}</dt><dd>{{ duration(detail.delayMS) }}</dd></div>
        <div><dt>{{ ui('时钟偏差') }}</dt><dd>{{ duration(detail.clock?.offset, true) }}</dd></div>
        <div><dt>{{ ui('不确定度参考') }}</dt><dd>{{ duration(detail.clock?.uncertainty) }}</dd></div>
      </dl>
      <p v-if="detail.clock" class="delivery-measured">
        {{ ui('最近对时') }} <time :datetime="detail.clock.measuredAt">{{ timeText(detail.clock.measuredAt, true) }}</time>
        · {{ ui('偏差为服务端时间减去采集端时间。') }}
      </p>
      <p v-else>{{ ui('暂无有效的双向对时记录。') }}</p>
      <p v-if="detail.delayMS !== undefined">{{ ui('送达滞后包含排队、传输和时钟偏差，可为负值，不能用于判断网络延迟。') }}</p>
      <p v-if="detail.stale" class="attention">{{ ui('显示的是上次收到快照时的记录，当前队列未知。') }}</p>
      <p v-else-if="detail.delayed" class="attention">{{ ui('采样已过期，本次接收可能是补传。') }}</p>
      <p v-if="detail.clockWarning" class="attention">{{ ui('采集时钟需核对') }}</p>
      <p v-if="detail.eventGap" class="attention">{{ ui('路径事件可能缺失') }}</p>
      <template v-if="detail.queue">
        <dl class="delivery-counts">
          <div><dt>{{ ui('待发批次') }}</dt><dd>{{ count(detail.queue.pending) }}</dd></div>
          <div><dt>{{ ui('累计丢弃批次') }}</dt><dd>{{ count(detail.queue.discarded) }}</dd></div>
          <div><dt>{{ ui('累计采样失败次数') }}</dt><dd>{{ count(detail.queue.sample_failures) }}</dd></div>
        </dl>
        <p>{{ ui('待发只统计当时排在这一批后面的批次。丢弃和采样失败从本次采集启动时累计，重启后重新计数。') }}</p>
        <p>{{ ui('批次丢弃不代表网络丢包，已发出的批次仍可能送达。') }}</p>
      </template>
      <p v-else>{{ ui('该次上报未提供队列计数。') }}</p>
      <ReceiptHistory v-if="opened" :source="source" @unauthorized="emit('unauthorized')"/>
    </div>
  </details>
</template>

<style scoped>
.delivery {
  grid-column: 2 / -1;
  min-width: 0;
  margin-top: -8px;
  color: var(--muted);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
  line-height: 1.55;
}
.delivery summary {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 4px 18px;
  list-style: none;
  cursor: pointer;
  padding-block: 3px;
}
.delivery summary::-webkit-details-marker { display: none }
.delivery-title { color: var(--green); font-weight: 600; display: inline-flex; align-items: center; gap: 3px }
.delivery-title svg { align-self: center; height: 14px; width: 14px }
.delivery[open] .delivery-title svg { transform: rotate(90deg) }
.delivery[open] .delivery-preview { display: none }
.delivery b { color: inherit; font-weight: 650; margin-inline-start: 3px }
.delivery-body { margin-top: 5px; padding: 14px 16px; border-radius: 10px; background: var(--soft) }
.delivery dl { margin: 0; display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); gap: 12px }
.delivery dd { margin: 2px 0 0; color: var(--ink); font-size: 13px; font-weight: 550 }
.delivery .delivery-time { margin-top: 12px }
.delivery .delivery-counts { padding-top: 12px; border-top: 1px solid var(--line); margin-top: 12px }
.delivery .delivery-counts dd { font-size: 18px }
.delivery p { margin: 6px 0 0 }
.delivery .attention { color: var(--warn) }
@media (max-width: 680px) {
  .delivery { grid-column: 1 / -1; margin-top: 0 }
  .delivery-body { padding: 12px }
  .delivery dl { grid-template-columns: 1fr; row-gap: 7px }
  .delivery dl > div { display: flex; gap: 12px; justify-content: space-between; align-items: baseline }
  .delivery dd { text-align: right; margin: 0 }
  .delivery .delivery-counts dd { font-size: 15px }
}
</style>
