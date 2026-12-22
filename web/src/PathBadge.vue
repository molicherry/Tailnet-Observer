<script setup lang="ts">
import { ui } from './locale'
import { ArrowUpRight, CircleHelp, Minus, Waypoints } from '@lucide/vue'
import { paths, type Direction } from './model'
defineProps<{ link: Direction; fresh: boolean }>()
</script>
<template>
  <span v-if="!fresh" class="neutral"><Minus/>{{ ui('未观测') }}</span>
  <span v-else-if="link.activity === 'idle'" class="neutral"><Minus/>{{ ui('空闲') }}</span>
  <span v-else-if="link.selection?.outcome === 'conflict'" class="path-conflict">
    <span :class="['badge', paths[link.path].tone]"><Waypoints/>{{ paths[link.path].label }}</span>
    <span :title="ui('不同采集器在同一方向的观测不同，详情中可比较证据')">{{ ui('观测冲突') }}</span>
  </span>
  <span v-else :class="['badge', paths[link.path].tone]">
    <CircleHelp v-if="link.path === 'unknown'"/><Waypoints v-else-if="link.path === 'peer_relay' || link.path === 'derp'"/><ArrowUpRight v-else/>
    {{ paths[link.path].label }}
  </span>
</template>

<style scoped>
.path-conflict { display: inline-flex; flex-direction: column; align-items: center; gap: 4px; color: #8c4a0f; font-size: 12px }
</style>
