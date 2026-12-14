<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { init, use, type ECharts } from 'echarts/core'
import { PieChart } from 'echarts/charts'
import { SVGRenderer } from 'echarts/renderers'
import type { View } from './model'

use([PieChart, SVGRenderer])
const props = defineProps<{ groups: View['groups'] }>()
const container = ref<HTMLDivElement>()
let chart: ECharts | undefined
let observer: ResizeObserver | undefined
function paint() {
  const data = props.groups.filter(group => group.count).map(g => ({
    name: g.label, value: g.count, itemStyle: { color: g.color },
  }))
  chart?.setOption({
    animation: false,
    series: [{
      type: 'pie', silent: true, radius: ['73%', '95%'], padAngle: data.length > 1 ? 2 : 0,
      label: { show: false }, labelLine: { show: false },
      emptyCircleStyle: { color: '#e9eef0' }, data,
    }],
  })
}
onMounted(() => {
  if (!container.value) return
  chart = init(container.value, undefined, { renderer: 'svg' })
  observer = new ResizeObserver(() => chart?.resize())
  observer.observe(container.value)
  paint()
})
watch(() => props.groups.map(g => g.count).join(','), paint)
onUnmounted(() => {
  observer?.disconnect()
  chart?.dispose()
})
</script>

<template><div ref="container" class="pie" aria-hidden="true"></div></template>
