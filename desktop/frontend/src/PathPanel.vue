<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ArrowRight, Bookmark, Check, ChevronDown, Route, Settings2 } from '@lucide/vue'
import { metric, modes, pathHints, probeDelta, reasons, states, type Panel, type PathAction, type Mode } from './paths'

const props = defineProps<{ panel: Panel; busy: boolean; feedback?: string }>()
const emit = defineEmits<{ apply: [action: PathAction] }>()
const opened = ref(false)
const editor = ref<HTMLElement>()
const target = ref('')
const mode = ref<Mode>('off')
const choices = ref<string[]>([])
const saved = computed(() => props.panel.paths.find(p => p.peer === target.value))
const active = computed(() => props.panel.paths.filter(p => p.relay))
const names = computed(() => new Map(props.panel.devices.map(d => [d.key, d.name])))
const reserved = computed(() => new Set(props.panel.paths.flatMap(p => p.relays.map(r => r.id))))
const peers = computed(() => props.panel.devices.filter(d => !reserved.value.has(d.key) &&
  (d.online || props.panel.paths.some(p => p.peer === d.key))))
const sites = computed(() => props.panel.devices.filter(d => d.key !== target.value &&
  !props.panel.paths.some(p => p.peer === d.key) && (d.online || choices.value.includes(d.key))))
const limit = computed(() => mode.value === 'manual' ? 1 : 3)
const changed = computed(() => mode.value !== (saved.value?.mode ?? 'off') ||
  choices.value.join() !== (saved.value?.relays.map(r => r.id).join() ?? ''))
const valid = computed(() => changed.value && !!target.value && (mode.value === 'off' ? !!saved.value :
  (saved.value || props.panel.paths.length < 8) && peers.value.some(d => d.key === target.value && d.online) &&
  choices.value.length > 0 && choices.value.length <= limit.value &&
  choices.value.every(key => sites.value.some(d => d.key === key && d.online))))
const info: Record<Mode, string> = {
  off: '由网络核心正常选路。关闭本对端的专用测量，直连不可用时仍可能走普通中继。',
  auto: '直连持续卡顿且中继明显更好时切换。直连稳定恢复后自动切回。',
  manual: '优先使用指定的内网中继。对端未确认或中继失效时，使用默认路径。',
  assist: '由对端决定何时切换。只跟随你在下方允许的中继。',
}
const ordered: Mode[] = ['off', 'auto', 'manual', 'assist']
const selected = computed(() => props.panel.devices.find(d => d.key === target.value))
const hints = computed(() => saved.value && pathHints(saved.value))
const delta = computed(() => saved.value && probeDelta(saved.value))
const preset = computed(() => props.panel.presets?.items.find(p => p.peer === target.value))
const canUse = computed(() => preset.value && preset.value.relays.every(id => sites.value.some(d => d.online && d.key === id)))
const repeat = computed(() => mode.value === preset.value?.mode && choices.value.join() === preset.value.relays.join())
const canSave = computed(() => saved.value && !changed.value && selected.value?.online && !repeat.value &&
  (preset.value || ((props.panel.presets?.items.length ?? 0) + (props.panel.presets?.hidden ?? 0) < 8)) &&
  saved.value.relays.every(r => sites.value.some(d => d.key === r.id && d.online)))
function prefill() {
  if (!preset.value || props.busy || !canUse.value) return
  mode.value = preset.value.mode
  choices.value = [...preset.value.relays]
}
const sampledAt = computed(() => {
  const d = new Date((saved.value?.updated ?? 0) * 1000)
  return [d.getHours(), d.getMinutes(), d.getSeconds()].map(t => String(t).padStart(2, '0')).join(':')
})
const readings = computed(() => {
  const p = saved.value
  return p ? [
    { id: '', name: '直连', state: p.direct.sent ? '已探测' : '未测到', quality: p.direct, note: hints.value?.direct },
    ...p.relays.map((r, i) => ({ id: r.id, name: names.value.get(r.id), state: p.relay === r.id ? '已选中' : states[r.state], quality: r.quality, note: hints.value?.relays[i] })),
  ] : []
})
function reset() {
  mode.value = saved.value?.mode ?? 'off'
  choices.value = saved.value?.relays.map(r => r.id) ?? []
}
watch(() => peers.value.map(d => d.key).join(), () => {
  if (!peers.value.some(d => d.key === target.value)) {
    target.value = active.value[0]?.peer ?? props.panel.paths[0]?.peer ?? peers.value[0]?.key ?? ''
  }
}, { immediate: true })
watch(() => [target.value, saved.value?.mode, saved.value?.relays.map(r => r.id).join()].join('/'), reset, { immediate: true })
function choose(next: Mode) {
  if (mode.value === next) return
  mode.value = next
  choices.value = next === 'off' ? [] : choices.value.slice(0, limit.value)
}
function toggle(key: string) {
  if (choices.value.includes(key)) choices.value = choices.value.filter(k => k !== key)
  else if (limit.value === 1) choices.value = [key]
  else if (choices.value.length < limit.value) choices.value.push(key)
}
function apply() {
  if (props.busy || !valid.value) return
  emit('apply', `path:${mode.value}:${[target.value, ...choices.value].join(':')}`)
}
async function edit(slot: string) {
  const peer = peers.value.find(d => d.slot === slot)
  if (!peer) return
  target.value = peer.key
  opened.value = true
  await nextTick()
  editor.value?.scrollIntoView({ block: 'nearest' })
  editor.value?.focus({ preventScroll: true })
}
defineExpose({ edit })
</script>

<template>
  <div ref="editor" tabindex="-1" class="path-picker" :class="{ opened }">
    <button class="path-toggle" :aria-expanded="opened" @click="opened = !opened">
      <span class="icon"><Route/></span><strong>路径选择</strong>
      <span v-if="active.length" class="status">
        经 {{ names.get(active[0].relay!) }} <ArrowRight/> {{ names.get(active[0].peer) }}
        {{ active.length > 1 ? '等 ' + active.length + ' 条' : '' }}
      </span>
      <span v-else class="status">{{ panel.paths.length ? panel.paths.length + ' 条设置 · 均使用默认路径' : '默认路径' }}</span>
      <span class="cta"><Settings2/>{{ opened ? '收起' : '管理内网中继' }}<ChevronDown/></span>
    </button>
    <p v-if="feedback && (!opened || !peers.length)" class="path-feedback" role="status">{{ feedback }}</p>
    <div class="sheet" v-if="opened">
      <div v-if="panel.presets && (panel.presets.items.length || panel.presets.hidden)" class="preset-top">
        <span>本机预设 {{ panel.presets.items.length + panel.presets.hidden }} / 8<span v-if="panel.presets.hidden"> · {{ panel.presets.hidden }} 条过期或设备不可用</span></span>
        <button :disabled="busy" @click="emit('apply', 'path:clear')">清除全部预设</button>
      </div>
      <div v-if="!peers.length" class="help">暂时没有可选的在线对端。请确认两端都在同一个 Tailnet。</div>
      <template v-else>
        <div class="target">
          <label for="path-peer">连接到</label>
          <select id="path-peer" v-model="target" :disabled="busy">
            <option v-for="d in peers" :key="d.key" :value="d.key">{{ d.name }}{{ d.online ? '' : ' · 离线' }}</option>
          </select>
          <span v-if="saved" class="status">{{ modes[saved.mode] }} · {{ saved.relay ? '经 ' + names.get(saved.relay) : '默认路径' }}</span>
        </div>
        <div v-if="saved" class="live">
          <div class="decision">
            <strong>{{ saved.relays.every(r => r.state === 'waiting_peer') ? '等待对端允许相同的内网中继' : reasons[saved.reason] }}</strong>
            <small v-if="hints?.wait">采样时剩余约 {{ hints.wait }} 秒</small>
            <small class="sampled-at">{{ sampledAt }} 采样</small>
          </div>
          <div class="readings">
            <div class="path-metrics axis"><span>最近 10 轮</span><span>往返</span><span>超时率</span><span>抖动</span><span>回包</span></div>
            <div class="path-metrics" v-for="(r, i) in readings" :key="r.id" :class="{ selected: r.id && r.id === saved.relay }">
              <span class="label"><strong>{{ r.name }}</strong><small>{{ r.state }}</small></span>
              <span>{{ metric(r.quality.rtt_ms) }}</span><span>{{ metric(r.quality.loss_pct, '%') }}</span>
              <span>{{ metric(r.quality.jitter_ms) }}</span><span>{{ r.quality.sent ? r.quality.replies + '/' + r.quality.sent : '—' }}</span>
              <div v-if="r.note" class="path-note" :class="{ voting: hints?.need && i === hints.target }">
                <span v-for="part in r.note.split(' · ')" :key="part" class="reading-part"
                      :class="{ limit: part.includes('超 '), qualified: part === '达到候选门槛' }">
                  <span v-if="hints?.need && i === hints.target && part.startsWith('连续确认')" class="votes" aria-hidden="true">
                    <i v-for="n in hints.need" :key="n" :class="{ filled: n <= hints.votes }"></i>
                  </span>{{ part }}
                </span>
              </div>
            </div>
          </div>
          <div class="delta" v-if="delta">
            <span>中继相对直连 · {{ delta.rounds }} 轮探测</span>
            <span v-for="row in delta.rows" :key="row.label">{{ row.label }} <b :class="row.tone">{{ row.value }}</b></span>
          </div>
          <div class="details">
            <span>{{ hints ? '分数越低越好。' : '' }}探测超时不等于业务丢包。</span>
            <span>中继数据包 · 发 {{ saved.sent.toLocaleString() }} / 收 {{ saved.received.toLocaleString() }}</span>
          </div>
          <details v-if="hints" class="explain">
            <summary>看懂本轮判断</summary>
            <p>直连和中继各看最近 10 轮。发出至少 6 轮且有相邻回包，才按往返毫秒数 + 2 × 抖动毫秒数 + 4 × 超时百分点计分。直连超时过多时，即使没有分数也可能切换。</p>
            <p>直连要持续劣化才会考虑改走中继。中继要有近期回应，往返不高于 180 ms、抖动不高于 30 ms、超时率不高于 5%。可比时要连续 3 轮同时领先至少 20 分和 20%。</p>
            <p>确认进度来自核心采样。直连地址或候选发生变化时会重新判断。默认路径仍可能经过普通中继。</p>
          </details>
        </div>
        <div class="preset" v-if="panel.presets && (preset || canSave)">
          <Bookmark aria-hidden="true" />
          <div>
            <strong v-if="preset">{{ modes[preset.mode] }} · {{ preset.relays.map(id => names.get(id)).join('、') }}</strong>
            <strong v-else>下次使用相同的中继</strong>
            <small v-if="preset && !canUse">候选正在作为其他选路的对端，暂不可填入。</small>
            <small v-else-if="repeat">{{ changed ? '已填入，请核对后应用。' : '当前设置与预设一致。' }}</small>
            <small v-else>在本机保留 30 天。填入后需手动应用。</small>
          </div>
          <button v-if="preset && !repeat" :disabled="busy || !canUse" @click="prefill">填入预设</button>
          <button v-if="canSave" :disabled="busy" @click="emit('apply', `path:save:${target}`)">{{ preset ? '更新预设' : '保存为预设' }}</button>
        </div>
        <div class="modes" role="group" aria-label="选路方式">
          <button v-for="m in ordered" :key="m" :aria-pressed="mode === m" :disabled="busy" @click="choose(m)">{{ modes[m] }}</button>
        </div>
        <p class="copy">{{ info[mode] }}</p>
        <div v-if="mode !== 'off'">
          <div class="select-title">
            <b>信任的内网 DERP</b><small>已选 {{ choices.length }} / {{ limit }}</small>
          </div>
          <div class="sites" v-if="sites.length" role="group" aria-label="允许的中继">
            <button v-for="d in sites" :key="d.key" :aria-pressed="choices.includes(d.key)" @click="toggle(d.key)"
              :disabled="busy || (!choices.includes(d.key) && (!d.online || (limit > 1 && choices.length >= limit)))">
              <Check v-if="choices.includes(d.key)"/>{{ d.name }}{{ d.online ? '' : ' · 离线' }}
            </button>
          </div>
          <p v-else class="help">还需要一台运行 Observer DERP 的在线设备。</p>
          <p class="help">候选来自本机可见的设备。只选已部署内网 DERP 的主机，两端需允许同一台。{{ mode === 'assist' ? '对端请选择「手动指定」或「自动择优」。' : '建议对端选择「配合对端」。' }}</p>
          <p v-if="!selected?.online" class="warn">对端已离线，可以恢复默认路径。</p>
          <p v-else-if="!saved && panel.paths.length >= 8" class="warn">最多同时管理 8 个对端，请先将其他对端恢复默认。</p>
        </div>
        <div class="foot">
          <small v-if="feedback" class="path-feedback" role="status">{{ feedback }}</small>
          <small v-else>核心重启后恢复默认。开启后约每 2 秒探测一次。</small>
          <button v-if="changed" @click="reset" :disabled="busy">撤销编辑</button>
          <button class="primary" @click="apply" :disabled="busy || !valid">{{ mode === 'off' ? '恢复默认' : '应用设置' }}</button>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.path-picker { margin: 14px 0; border:1px solid #dae6e5; border-radius:12px; background:var(--paper); scroll-margin:12px }
.path-toggle { width:100%; border:none; gap:10px; padding:10px 14px; background:#f6faf9; border-radius:12px; display:flex; flex-wrap:wrap; justify-content:flex-start }
.path-toggle .icon { display:grid; place-items:center; width:28px; height:28px; border-radius:8px; color:#086956; background:#def3ea }
.path-toggle strong { font-size:14px }
.status,.cta,.target,.select-title,.details,.foot,.sites { display:flex; align-items:center; gap:8px; flex-wrap:wrap }
.status,.help,.details,.foot small,small { font-size:12px; font-weight:400; color:var(--muted); overflow-wrap:anywhere }
.cta { color:var(--teal); margin-left:auto }
.opened .cta svg:last-child { transform:rotate(180deg) }
.sheet { padding:14px 16px; border-top:1px solid var(--stroke); font-size:13px; min-width:0 }
.target { font-weight:600 }
select { border:1px solid #c9dcdb; background:var(--paper); color:inherit; padding:7px 9px; font:inherit; border-radius:7px; max-width:100%; width: min(215px,80%) }
.live { margin:14px 0 }
.decision { display:flex; gap:5px 9px; align-items:baseline; flex-wrap:wrap; margin:0 0 8px }
.sampled-at { margin-left:auto; font-variant-numeric:tabular-nums }
.path-note { grid-column:1/-1; display:flex; flex-wrap:wrap; gap:4px 10px; text-align:left; font-weight:400; font-size:12px; color:var(--muted); line-height:1.6; overflow-wrap:anywhere }
.reading-part { display:inline-flex; align-items:center; gap:4px; flex-wrap:wrap; font-variant-numeric:tabular-nums }
.reading-part.limit { color:#97520e }
.reading-part.qualified { color:var(--teal) }
.voting .reading-part:last-child { color:var(--teal); font-weight:600 }
.votes { display:inline-flex; gap:3px }
.votes i { display:block; width:13px; height:5px; border-radius:3px; background:#cadcdb }
.votes i.filled { background:var(--teal) }
.explain { font-size:12px; color:var(--muted); line-height:1.6 }
.explain summary { cursor:pointer; color:var(--teal); width:fit-content }
.explain p { margin:6px 0 }
.readings { background:#f6f9fa; border-radius:9px; padding:6px 10px; font-size:12px }
.path-metrics { display:grid; grid-template-columns:minmax(100px,1.7fr) repeat(3,minmax(72px,1fr)) 54px; gap:6px; align-items:center; text-align:right; padding:6px 0 }
.path-metrics+.path-metrics { border-top:1px solid #e1eaed }
.path-metrics :first-child { text-align:left }
.axis { color:var(--muted) }
.label { display:flex; align-items:center; gap:6px; flex-wrap:wrap; overflow-wrap:anywhere; min-width:0 }
.selected,.selected small { color:var(--teal); font-weight:600 }
.details { margin:7px 0; justify-content:space-between }
.preset, .preset-top, .delta { display:flex; align-items:center; flex-wrap:wrap; gap:7px 12px; font-size:12px; color:var(--muted) }
.preset-top { margin-bottom:9px; justify-content:space-between }
.preset-top button { font-size:12px; min-height:24px; padding:0; border:none; color:var(--teal); background:none }
.preset { background:#f6f9fa; border:1px solid var(--stroke); border-radius:10px; padding:10px 12px; margin-top:12px }
.preset > svg { width:17px; height:17px; color:var(--teal) }
.preset > div { display:grid; gap:3px; flex:1 1 180px; min-width:0; overflow-wrap:anywhere }
.preset strong { color:#26464c; font-size:13px }
.preset button { min-height:29px; padding:4px 9px; font-size:12px }
.delta { padding:9px 0 4px; font-variant-numeric:tabular-nums }
.delta b { font-weight:600 }
.delta .lower { color:var(--teal) }
.delta .higher { color:var(--amber) }
.modes { background:#eff4f5; border-radius:10px; display:grid; grid-template-columns:repeat(4,1fr); margin:14px 0 8px; padding:3px; gap:3px }
.modes button { border-color:transparent; background:none; padding:5px; color:#455e67; min-height:33px; border-radius:8px }
.modes [aria-pressed=true] { color:var(--teal); background:#fff; border-color:#dbe8e5; box-shadow:0 1px 3px #0d463d0d }
.copy { margin:0 0 12px; color:#38545b }
.sites { max-height:128px; overflow:auto; padding:5px 2px; margin:3px -2px }
.sites button { padding:5px 10px; font-size:12px; min-height:31px; max-width:100%; overflow-wrap:anywhere }
.sites [aria-pressed=true] { background:var(--chip); color:var(--teal); border-color:#78b6a3 }
.foot { padding-top:12px; margin-top:14px; border-top:1px solid var(--stroke); justify-content:flex-end }
.foot small { flex:1 1 205px }
.warn { color:var(--amber) }
.foot small.path-feedback, p.path-feedback { color:var(--teal); font-weight:500 }
p.path-feedback { margin:0; padding:8px 14px; font-size:12px }
@container (max-width:500px) {
  .modes { grid-template-columns:1fr 1fr }
  .path-metrics { grid-template-columns:repeat(4,1fr); font-size:11px; text-align:center; gap:3px }
  .path-metrics > span:first-child { grid-column:1/-1 }
  .path-metrics.axis span:first-child { display:none }
  .sheet { padding:12px }
}
</style>
