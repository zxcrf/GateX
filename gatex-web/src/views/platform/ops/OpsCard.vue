<template>
  <section class="gx-card min-w-0 p-4">
    <div class="mb-4 flex min-h-[24px] flex-wrap items-center justify-between gap-x-2 gap-y-1">
      <h3 class="gx-card-title">{{ title }}</h3>
      <slot name="action" />
    </div>
    <slot />
  </section>
</template>

<script setup lang="ts">
/** A card of the ops page and of the dashboard's ops panels: the title every card has, what it offers at the right, its content. */
defineProps<{ title: string }>()
</script>
