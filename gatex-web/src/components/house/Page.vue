<script setup lang="ts">
/**
 * 页面容器：默认是一个流动页（内容随布局层滚动）。
 * `fill` 把页面变为一屏（h-full flex 列，页内自管滚动）：谁占剩余高度、谁内部滚动，
 * 由页面用 `Pane` 标出 —— 一屏布局见 docs/gatex/frontend-style.md。
 * 不加 overflow-hidden：固定区撑爆一屏时由壳的滚动盒（AppLayout main）兜底。
 */
withDefaults(defineProps<{ fill?: boolean }>(), { fill: false })
</script>

<template>
  <div :class="['flex flex-col gap-4 px-5 py-4', fill && 'h-full min-h-0']">
    <slot />
  </div>
</template>
