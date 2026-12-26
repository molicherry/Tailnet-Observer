<script setup lang="ts">
import { routeText, routeTitle, type Path } from './links'

defineProps<{ path: Path; relay?: string; inactive?: string; current?: boolean; aggregate?: boolean }>()
</script>

<template>
  <span class="route" :class="inactive ? 'unknown' : path"
    :title="aggregate ? '按路径类型汇总，不归给某一台中继' : (current ? '当前路径 · ' : '') + (inactive || routeTitle(path, relay))">
    {{ inactive || routeText(path, aggregate ? undefined : relay) }}
  </span>
</template>

<style scoped>
.route { justify-self: start; min-width: 0; max-width: 100%; border-radius: 6px; font-size: 12px; padding: 3px 8px; background: #eef2f5; color: #526875; white-space: normal; overflow-wrap: anywhere; font-weight: 550; }
.direct_ipv4 { color: #036b53; background: #e2f6ee; }
.direct_ipv6 { color: #09677e; background: #ddf4fb; }
.peer_relay { color: #6342a9; background: #f0eaff; }
.derp { color: #93530b; background: #fff2d8; }
</style>
