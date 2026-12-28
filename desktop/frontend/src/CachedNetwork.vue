<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowRight, CheckCircle2, CircleHelp, Clock3, Radio, Router, Unplug } from '@lucide/vue'
import { describeNetwork } from './environment'
import type { Report } from './model'

import { networkClues } from './underlay'
import type { Connections } from './links'
import type { Panel } from './paths'

const props = defineProps<{ report: Report; links?: Connections; transport?: Panel }>()
const emit = defineEmits<{ connections: [] }>()
const selected = ref('')
const clues = computed(() => networkClues(props.report, props.links, props.transport))
const clue = computed(() => clues.value.find(c => c.slot === selected.value) ?? clues.value[0])
const cached = computed(() => describeNetwork(props.report))
</script>

<template>
  <section aria-labelledby="underlay" class="underlay">
    <div class="caption">
      <h3 id="underlay"><Router/>底层网络</h3>
      <span v-if="cached"><Clock3/>核心检查于 {{ cached.at }}</span>
    </div>
    <template v-if="cached">
      <div class="families">
        <div v-for="f in cached.families" :key="f.ip" :class="['family', f.tone]">
          <span>{{ f.ip }} · UDP / STUN</span>
          <div class="reply">
            <b><CheckCircle2 v-if="f.tone === 'verified'"/><Unplug v-else-if="f.tone === 'quiet'"/><CircleHelp v-else/>{{ f.label }}</b>
            <span>{{ f.detail }}</span>
          </div>
        </div>
      </div>
      <div class="mapping">
        <span>IPv4 映射 <b>{{ cached.mapping }}</b></span>
        <span v-for="p of cached.protocols" :key="p.name">{{ p.name }} <b>{{ p.result }}</b></span>
      </div>
      <div v-if="clue" class="evidence" aria-label="网络变化线索">
        <div class="caption">
          <strong><bdi>{{ clue.name }}</bdi> · {{ clue.kind === 'R04' ? 'IPv6 回应与路径同时段变化' : '直连探测与 STUN 都未见回应' }}</strong>
          <select v-if="clues.length > 1" aria-label="查看其他方向" :value="clue.slot" @change="selected = ($event.target as HTMLSelectElement).value">
            <option v-for="(item, i) in clues" :key="item.slot" :value="item.slot">{{ i + 1 }} / {{ clues.length }} · {{ item.name }} · {{ item.kind }}</option>
          </select>
        </div>
        <small>{{ clue.kind }} · underlay-1 · 置信度低 · 本机观测</small>
        <template v-if="clue.kind === 'R04'">
          <p>IPv6 STUN 在 {{ clue.before }} 有回应，{{ clue.after }} 未见回应。{{ clue.transition }} 从 IPv6 直连切至 <b>{{ clue.route }}</b>。</p>
          <p>本机发送计数在两段都增加了。直连 {{ clue.direct }}，新路径 {{ clue.following }}。</p>
          <p>请核对当时的网络接口、IPv6 出口和其他对端。也可能是正常择路，未确认业务中断。</p>
          <button @click="emit('connections')">查看路径事件<ArrowRight/></button>
        </template>
        <template v-else>
          <p>{{ clue.check }} 两种地址族均尝试 STUN，未见回应。{{ clue.updated }} 的选路窗口中，直连回应 <b>0 / {{ clue.trials }}</b>，经 <bdi>{{ clue.relay }}</bdi> 回应 <b>{{ clue.replies }} / {{ clue.total }}</b>。</p>
          <p>请核对本机 UDP 限制、代理和其他设备的直连情况。中继也可能经过其他线路，探测超时不能证明业务丢包。</p>
        </template>
      </div>
      <p class="note"><Radio/>只读本机已有记录。未收到回应不能证明 UDP 被封锁，发现协议也不代表已建立映射。</p>
    </template>
    <p v-else class="note">未取得近 15 分钟内的核心记录。旧版可能不提供此项。刷新页面不会触发网络探测。</p>
  </section>
</template>

<style scoped>
.underlay { grid-column:1 / -1; min-width:0; container-type:inline-size }
.caption,.caption span,.mapping,.mapping span,.reply,.reply b,.note { display:flex; align-items:center; gap:7px }
.caption,.reply { flex-wrap:wrap; justify-content:space-between }
.caption span,.family span,.mapping,.note { font-size:12px; color:var(--muted) }
.caption span svg,.note svg { width:15px; height:15px; color:var(--teal) }
.families { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:12px; margin:14px 0 12px }
.family { border:1px solid var(--stroke); border-radius:10px; padding:10px 14px; background:#f6f9fa }
.verified { border-color:#c8e6db; background:#f1faf6; color:var(--teal) }
.quiet { border-color:#eadcbd; background:#fffbf3; color:var(--amber) }
.reply { margin-top:4px }
.reply b { font-weight:600; font-size:15px }
.mapping { flex-wrap:wrap; gap:5px 20px }
.mapping b { font-weight:550; color:#15403d }
.evidence { background:#fffbf3; border-left:3px solid #d29342; border-radius:6px; padding:12px 14px; margin-top:14px; overflow-wrap:anywhere }
.evidence strong, .evidence small { color:var(--amber) }
.evidence strong { min-width:0; font-size:14px }
.evidence small { font-size:12px }
.evidence p { margin:5px 0 0; font-size:13px; line-height:1.65; font-variant-numeric:tabular-nums }
.evidence button { margin-top:9px; min-height:32px; padding:5px 9px; font-size:12px }
.evidence select { font:inherit; font-size:13px; padding:5px 9px; border-radius:8px; border:1px solid var(--stroke); background:var(--paper); color:inherit; max-width:100% }
.note { line-height:1.65; margin:10px 0 0; align-items:flex-start }
.note svg { margin-top:2px }
@container (max-width:466px) {
  .families { grid-template-columns:minmax(0,1fr); gap:7px }
  .mapping { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); column-gap:10px }
  .mapping span { flex-wrap:wrap; gap:2px 6px }
}
</style>
