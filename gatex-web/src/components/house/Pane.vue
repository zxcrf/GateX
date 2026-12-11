<template>
  <div :class="['min-h-0 flex-1', scroll && 'overflow-y-auto']">
    <slot />
  </div>
</template>

<script setup lang="ts">
/**
 * 一屏页面（Page fill）里的滚动区原语：占剩余高度（多个 Pane 平分），内容超出时区内滚动，
 * 不超出时内容靠顶、无滚动条。
 * `scroll` 给内容自身不滚的区块（卡片流、面板）；表格区块不用 —— GxDataTable 自己就是滚动容器
 * （.table-wrapper 为 flex:1 min-h-0 overflow-y:auto，表头 sticky 钉住、只有表体滚）。
 */
withDefaults(defineProps<{ scroll?: boolean }>(), { scroll: false })
</script>
