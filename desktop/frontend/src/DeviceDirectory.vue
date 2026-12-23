<script lang="ts">
// Serialize the last detach with a subsequent mount, including a rapid
// Devices → Connections → Devices transition. No device data crosses here.
let order = Promise.resolve()
</script>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Monitor, RefreshCw } from '@lucide/vue'

const props = defineProps<{ revision: string }>()
defineEmits<{ inspect: [] }>()
const host = ref<HTMLElement>()
const state = ref<'loading' | 'ready' | 'inactive' | 'bounds' | 'unavailable'>('loading')
let live = false
let seq = 0
let frame = 0
let retries = 0
let retry: number | undefined
let expiry: number | undefined
let resize: ResizeObserver | undefined
let last = ''

function detach() {
  seq++
  last = ''
  clearTimeout(retry)
  clearTimeout(expiry)
  cancelAnimationFrame(frame)
  const api = window.go?.main?.Desktop
  if (!api?.Directory) return
  order = order.then(async () => {
    try { await api.Directory!('', 0, 0, 0, 0, 0, 0) }
    catch { /* Native visibility checks and expiry also retire the view. */ }
  })
}
function sync() {
  if (!live || document.hidden || !host.value) return
  const api = window.go?.main?.Desktop
  if (!api?.Directory) { state.value = 'unavailable'; return }
  const box = host.value.getBoundingClientRect()
  const header = document.querySelector('main > header')?.getBoundingClientRect()
  const x = Math.max(0, Math.ceil(box.left))
  const y = Math.max(48, Math.ceil(box.top), Math.ceil(header?.bottom ?? 0))
  const w = Math.floor(Math.min(box.right, innerWidth)) - x
  const h = Math.floor(Math.min(box.bottom, innerHeight)) - y
  const revision = props.revision
  const geometry: [number, number, number, number, number, number] = [x, y, w, h, innerWidth, innerHeight]
  const key = [revision, ...geometry].join('/')
  if (key === last) return
  if (w < 290 || h < 184) {
    detach()
    state.value = 'bounds'
    return
  }
  const requested = ++seq
  last = key
  order = order.then(async () => {
    if (!live || requested !== seq || document.hidden) return
    let result: unknown
    try { result = await api.Directory!(revision, ...geometry) }
    catch { result = 'unavailable' }
    if (!live || requested !== seq || document.hidden) return
    if (result === 'ready') {
      retries = 0
      state.value = 'ready'
      return
    }
    if (result === 'busy' && retries++ < 5) {
      last = ''
      retry = window.setTimeout(schedule, 250)
      return
    }
    state.value = result === 'inactive' || result === 'bounds' ? result : 'unavailable'
  })
}
function schedule() {
  cancelAnimationFrame(frame)
  frame = requestAnimationFrame(sync)
}
function renew() {
  retries = 0
  last = ''
  clearTimeout(expiry)
  expiry = window.setTimeout(() => { detach(); state.value = 'unavailable' }, 60000)
  schedule()
}
function visibility() {
  if (document.hidden) { detach(); state.value = 'loading' }
  else renew()
}
function focus() {
  // A minimized native host may have retired its child while WebView2
  // remained visible. Rebind without clearing an already visible list.
  if (state.value === 'inactive' || state.value === 'ready') {
    last = ''
    schedule()
  }
}
watch(() => props.revision, renew, { flush: 'post' })
onMounted(() => {
  live = true
  resize = new ResizeObserver(schedule)
  resize.observe(host.value!)
  window.addEventListener('resize', schedule)
  window.addEventListener('scroll', schedule, { passive: true })
  window.addEventListener('focus', focus)
  document.addEventListener('visibilitychange', visibility)
  renew()
})
onBeforeUnmount(() => {
  live = false
  resize?.disconnect()
  window.removeEventListener('resize', schedule)
  window.removeEventListener('scroll', schedule)
  window.removeEventListener('focus', focus)
  document.removeEventListener('visibilitychange', visibility)
  detach()
})
</script>

<template>
  <div ref="host" class="native-directory" :data-state="state" aria-label="本机设备与地址" role="group">
    <div v-if="state !== 'ready'" class="directory-hint" role="status">
      <Monitor/>
      <p v-if="state === 'loading'">正在载入本机设备…</p>
      <p v-else-if="state === 'inactive'">请将客户端切回前台。</p>
      <p v-else-if="state === 'bounds'">请放大窗口以显示完整清单。</p>
      <p v-else>本次未能显示清单，请重新核对本机状态。</p>
      <button v-if="state === 'inactive' || state === 'unavailable'" @click="$emit('inspect')"><RefreshCw/>重新检查</button>
    </div>
  </div>
</template>
