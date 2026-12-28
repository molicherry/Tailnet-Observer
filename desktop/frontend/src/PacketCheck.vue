<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Activity, ArrowRight, Check, ChevronDown, CircleAlert, Clock3, LoaderCircle, Play, ShieldCheck, X } from '@lucide/vue'
import { packetReading, packetTime, type CheckAction, type Panel } from './packet'

const props = defineProps<{
  panel: Panel
  busy: boolean
  checking: boolean
  canceling: boolean
  notice: string
}>()
const emit = defineEmits<{ start: [action: CheckAction]; cancel: [] }>()
const selected = ref('')
const withDNS = ref(false)
const device = computed(() => props.panel.devices.find(d => d.key === selected.value))
const result = computed(() => selected.value === props.panel.last && !props.checking ? props.panel.result : undefined)
const details = computed(() => result.value && packetReading(result.value))
const time = (ms: number) => new Date(ms).toLocaleTimeString('zh-CN', { hour12: false })
watch(() => props.panel, (value) => {
  if (!device.value) selected.value = ''
  if (!value.dns) withDNS.value = false
})
watch(selected, () => { withDNS.value = false })

function start() {
  if (!device.value || props.busy) return
  const kind = withDNS.value && props.panel.dns ? 'dns' : 'ip'
  withDNS.value = false
  emit('start', ('packet:' + kind + ':' + device.value.key) as CheckAction)
}
</script>

<template>
  <section class="packets" aria-labelledby="packet-title">
    <div class="line">
      <h3 id="packet-title"><Activity/>对端体检</h3>
      <span class="private"><ShieldCheck/>结果仅本机可见</span>
    </div>
    <p>对比小包和大包能否通过隧道。每次只检查一台在线业务设备，不能选择监控接收端。</p>
    <template v-if="panel.devices.length">
      <div class="picker">
        <label for="packet-device">在线设备</label>
        <select id="packet-device" v-model="selected" :disabled="busy">
          <option value="">请选择设备</option>
          <option v-for="item in panel.devices" :key="item.key" :value="item.key">{{ item.name }}</option>
        </select>
        <button v-if="checking" type="button" @click="emit('cancel')" :disabled="canceling">
          <X/>{{ canceling ? '正在取消' : '取消体检' }}
        </button>
        <button v-else type="button" class="primary" @click="start" :disabled="busy || !device">
          <Play/>开始体检
        </button>
      </div>
      <label v-if="panel.dns" class="check">
        <input type="checkbox" v-model="withDNS" :disabled="busy || !device"/>
        <span>同时检查系统 DNS<small>仅查询这台设备的 MagicDNS 全名，系统可能把查询发往上游。</small></span>
      </label>
      <p v-else class="small">本机未使用网络 DNS 设置，体检仅对比 IP 回显。</p>
      <p class="small limits">发送 3 个 IPv4 回显包，可能维持 NAT 或改变路径。同一设备间隔 5 分钟，每小时共用 12 组额度。</p>
    </template>
    <p v-else class="small">暂时没有可核实的在线 IPv4 对端，未发起检查。</p>

    <p v-if="checking || notice" role="status" class="notice-local">
      <LoaderCircle v-if="checking" class="spin"/><CircleAlert v-else/>
      {{ checking ? (canceling ? '正在结束本次检查…' : '等待本机确认或检查结果，请稍候…') : notice }}
    </p>
    <div v-if="result && details && device" class="reading" role="group" aria-label="本次体检结果">
      <div class="line">
        <strong>本机 <ArrowRight/> <bdi>{{ device.name }}</bdi></strong>
        <span class="private"><Clock3/>{{ time(result.started) }} 至 {{ time(result.ended) }} · {{ details.replies }}/3 回显</span>
      </div>
      <div class="rounds">
        <div v-for="(e, i) of result.echoes" :key="i" :class="['round', e.outcome]">
          <span>{{ ['小包', '大包', '复测小包'][i] }} · {{ e.bytes }} 字节</span>
          <b><Check v-if="e.outcome === 'reply'"/><CircleAlert v-else/>{{ packetTime(e) }}</b>
        </div>
      </div>
      <div class="facts">
        <span>核心选路 <b>{{ details.path }}</b></span>
        <span>系统 DNS <b>{{ details.dnsText }}</b></span>
      </div>
      <div v-if="details.sizeClue || details.dnsClue" class="clues">
        <p v-if="details.sizeClue"><b>R13 · 低置信度</b> 小包正常，大包超时。建议核查分片、路径 MTU 和代理链路，也可能是偶发丢包。</p>
        <p v-if="details.dnsClue"><b>R14 · 低置信度</b> IP 有回复，域名没有解析到设备地址。请检查 DNS 接管顺序和域名例外。</p>
      </div>
      <p v-if="details.tooBig" class="small">系统报告包过大，已单独列出，不计为超时。</p>
      <p v-if="result.selected === 'unknown'" class="small">缺少连续的相同选路记录，不按同一路径比较包大小。</p>
      <p v-if="!details.replies && !details.tooBig" class="small">三次均未收到回显。对端可能限制 ICMP，无法据此判定离线。</p>
      <div class="foot">
        <span>结果保留 5 分钟，不上传，不写入导出摘要。</span>
        <details>
          <summary>测量方法与限制<ChevronDown/></summary>
          <p class="small">方法 {{ result.method }} · 隧道内 IPv4 设置 DF，大小含 IPv4 和 ICMP 头，耗时含本机处理。选路记录不能确认每个包的实际路径。</p>
          <p class="small">未测物理 MTU、外层分片、浏览器解析或业务请求。测试流量可能计入隧道总量。</p>
        </details>
      </div>
    </div>
  </section>
</template>

<style scoped>
.packets { grid-column:1 / -1; min-width:0; container-type:inline-size }
.line,.picker,.facts,.notice-local { display:flex; flex-wrap:wrap; align-items:center; gap:9px 14px }
.line { justify-content:space-between; margin-bottom:9px }
.private,.line strong,.round b,.check { display:flex; align-items:center; gap:7px }
.private { color:var(--muted); font-size:12px; flex-wrap:wrap }
.private svg,.line strong svg { color:var(--teal); width:15px }
.line strong { flex-wrap:wrap; font-size:15px; overflow-wrap:anywhere }
.line strong bdi { min-width:0 }
.picker { margin:16px 0 12px; font-size:13px; font-weight:600 }
.picker select { flex:1; min-width:0; max-width:420px; height:38px; font:inherit; font-weight:400;
  padding:0 10px; background:var(--paper); color:inherit; border:1px solid #b6c7cc; border-radius:9px }
.check { cursor:pointer; font-size:13px; align-items:flex-start; font-weight:600 }
.check input { flex:none; width:16px; height:16px; margin:2px 2px 0 0; accent-color:var(--teal) }
.small,.check small,.facts,.round span { color:var(--muted); font-weight:400; font-size:12px }
.check small { margin-left:8px }
.limits { margin-top:7px }
.notice-local { background:#eff6fa; color:#264c68; border-radius:9px; margin-top:12px; padding:10px 13px }
.foot { display:flex; flex-wrap:wrap; align-items:baseline; gap:5px 14px; color:var(--muted); font-size:12px; margin-top:10px }
.foot details { border:0; padding:0; background:none }
.foot summary { padding:0; font-size:12px; color:var(--teal); font-weight:600 }
.foot details[open] svg { transform:rotate(180deg) }
.foot p { margin:3px 0 0 }
.reading { border-top:1px solid var(--stroke); padding-top:16px; margin-top:15px }
.rounds { display:grid; grid-template-columns:repeat(3,minmax(0,1fr)); gap:10px; margin:13px 0 }
.round { border:1px solid #eadcbd; border-radius:10px; background:#fffbf3; padding:11px 14px; color:var(--amber) }
.round.reply { border-color:#cce7df; background:#f2faf8; color:var(--teal) }
.round b { margin-top:4px; font-weight:600; font-size:15px }
.facts { gap:7px 25px; margin-bottom:9px }
.facts b { color:#244349; font-weight:600; margin-left:4px }
.clues { padding:10px 14px; border-radius:9px; background:#fff6e4; margin:10px 0 }
.clues p { color:#784410 }
.clues p + p { margin-top:6px }
.clues b { margin-right:6px }
@container (max-width:560px) {
 .rounds { grid-template-columns:1fr; gap:6px }
 .round { display:flex; align-items:center; justify-content:space-between; gap:4px; flex-wrap:wrap; padding:9px 11px }
 .round b { font-size:13px; margin:0 }
 .check small { display:block; margin:2px 0 }
}
@container (max-width:380px) {
 .picker label { flex-basis:100% }
 .picker button,.picker select { flex:1 0 100% }
}
</style>
