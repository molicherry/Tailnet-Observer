<script setup lang="ts">
import { ui } from './locale'
import { modeName, pathTitle, timeText, type Comparison } from './model'
defineProps<{ selection: Comparison; from: string; to: string }>()
const outcomes = { conflict: ui('观测冲突'), dual_corroborated: ui('观测一致'), single_observed: ui('单一有效观测') }
</script>

<template>
  <section class="comparison" :aria-label="ui('采集视角对照')">
    <div class="comparison-title">
      <h3>{{ from }} → {{ to }}</h3>
      <span :class="['badge', selection.outcome === 'conflict' ? 'amber' : selection.comparable ? 'green' : 'gray']">
        {{ !selection.comparable ? ui('未确认同一核心') : selection.outcome ? outcomes[selection.outcome] : ui('无新鲜路径') }}
      </span>
    </div>
    <ul>
      <li v-for="item in selection.observations" :key="item.agent">
        <b>{{ modeName({ agent_id: item.agent, mode: item.mode }) }}</b>
        <span>{{ pathTitle(item.path, item.relay_name) }}</span>
        <span>{{ timeText(item.observed_at) }}</span>
        <span v-if="item.agent === selection.preferred" class="badge green">{{ ui('优先参考') }}</span>
      </li>
    </ul>
    <p class="hint">{{ selection.comparable ? ui('按同一核心、同一方向比较有效观测。下方历史仅来自当前视角。') : ui('两个采集器分别保留记录，不确定优先级。') }}</p>
  </section>
</template>

<style scoped>
.comparison { margin: 14px var(--pad); border: 1px solid var(--line); border-radius: 10px; padding: 14px }
.comparison-title, li { display: flex; align-items: center; gap: 8px 14px; flex-wrap: wrap }
.comparison-title { justify-content: space-between }
h3 { font-size: 14px; overflow-wrap: anywhere }
ul { list-style: none; padding: 0; margin: 10px 0 }
li { padding-block: 5px; color: var(--muted); font-size: 13px; font-variant-numeric: tabular-nums }
li b { min-width: 34px; color: var(--ink) }
li > span:first-of-type { min-width: 80px; color: var(--ink) }
</style>
