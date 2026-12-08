<template>
  <section class="gx-card min-w-0 overflow-hidden" data-test="ops-overview">
    <header class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 p-4">
      <slot name="header" />
    </header>
    <!-- Hairlines part the zones (the grey of the gaps is the line); nothing sits in a box of its own. -->
    <div class="grid grid-cols-1 gap-px border-t border-border bg-border xl:grid-cols-[minmax(340px,4fr)_minmax(0,8fr)]">
      <!-- The health of the window and the rate right now: what to look at first. -->
      <div class="flex min-w-0 flex-wrap items-stretch gap-x-5 gap-y-4 bg-surface p-4">
        <slot name="live" />
      </div>
      <slot name="tiles" />
    </div>
    <div class="border-t border-border">
      <slot name="system" />
    </div>
  </section>
</template>

<script setup lang="ts">
/**
 * The one card at the top of the ops page (upstream's header card): its own header (filters, refresh), the health and
 * the realtime rate on the left, the seven figures of the window on the right, and the system figures along the bottom.
 * The zones and the figures inside them are parted by hairlines alone.
 */
</script>
