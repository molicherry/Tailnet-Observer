<script setup lang="ts">
import { ArrowUpRight, CircleHelp, Minus, Waypoints } from '@lucide/vue'
import { paths, type Direction } from './model'
defineProps<{ link: Direction; fresh: boolean }>()
</script>
<template>
  <span v-if="!fresh" class="neutral"><Minus/>未观测</span>
  <span v-else-if="link.activity === 'idle'" class="neutral"><Minus/>空闲</span>
  <span v-else :class="['badge', paths[link.path].tone]">
    <CircleHelp v-if="link.path === 'unknown'"/><Waypoints v-else-if="link.path === 'peer_relay'"/><ArrowUpRight v-else/>
    {{ paths[link.path].label }}
  </span>
</template>
