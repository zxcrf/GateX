<template>
  <section class="flex min-w-0 flex-col bg-surface px-4 pt-3">
    <!-- The title row stays at the top; the figures are centred in what is left (a tile is as tall as the tallest of its row). -->
    <div class="flex min-h-[20px] flex-wrap items-center justify-between gap-x-2 gap-y-1">
      <h3 class="gx-kpi-label">{{ title }}</h3>
      <slot name="action" />
    </div>
    <!-- As much room above the figures as below them, down to the tile's edge. -->
    <div class="flex flex-1 flex-col justify-center py-2.5" data-test="ops-tile-body">
      <slot />
    </div>
  </section>
</template>

<script setup lang="ts">
/**
 * A cell of the overview card of the ops page: a label and its figures on the card's own white; the grid it sits in
 * draws the hairlines and stretches the cells of a row to one height. The title row keeps to the top, the figures
 * sit in the middle of the rest.
 */
defineProps<{ title: string }>()
</script>
