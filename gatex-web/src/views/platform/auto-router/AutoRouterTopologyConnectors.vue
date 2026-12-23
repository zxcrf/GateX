<template>
  <svg
    class="pointer-events-none absolute inset-0 hidden lg:block"
    :width="width"
    :height="height"
    :viewBox="`0 0 ${Math.max(width, 1)} ${Math.max(height, 1)}`"
    aria-hidden="true"
    data-test="ar-connectors"
  >
    <path
      v-for="p in paths"
      :key="p.key"
      :d="p.d"
      fill="none"
      :stroke-width="p.kind === 'preview' ? 1.75 : 2"
      stroke-linecap="round"
      :class="p.kind === 'shadow-forward' ? 'stroke-warning-500' : p.kind === 'preview' ? 'stroke-fg-muted opacity-60' : 'stroke-brand-500'"
      :stroke-dasharray="p.kind === 'shadow-log' || p.kind === 'preview' ? '6 5' : undefined"
      :data-kind="p.kind"
      data-test="ar-connector"
    />
  </svg>
</template>

<script setup lang="ts">
/**
 * 原生 SVG 连线层：只渲染拓扑组件算好的三次贝塞尔路径，不持有任何状态。
 * 窄屏（< 1024px）由 `hidden lg:block` 隐藏，拓扑改为上下堆叠。
 */
export interface ConnectorPath {
  key: string
  kind: 'active' | 'shadow-log' | 'shadow-forward' | 'preview'
  d: string
}

defineProps<{
  width: number
  height: number
  paths: ConnectorPath[]
}>()
</script>
