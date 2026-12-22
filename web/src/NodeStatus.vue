<script setup lang="ts">
import { ui } from './locale'
import { KeyRound } from '@lucide/vue'
import { connections, timeText, type NodeRow } from './model'
defineProps<{ node: NodeRow }>()
</script>

<template>
  <span class="node-status">
    <span class="connection" :data-state="node.connection">
      <i aria-hidden="true"></i>{{ connections[node.connection] }}
    </span>
    <span v-if="node.keyExpired" class="key-warning" :title="node.keyExpiry ? timeText(node.keyExpiry, true) : undefined">
      <KeyRound aria-hidden="true"/>{{ ui('密钥已过期') }}
    </span>
  </span>
</template>
