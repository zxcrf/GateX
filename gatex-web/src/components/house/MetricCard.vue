<template>
  <!-- AIStack users page Metric: a compact card, a 40px brand-50 icon tile on the left, the label above a large figure -->
  <div class="gx-card flex items-center gap-3 p-4">
    <span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-brand-50 text-lg text-brand-600" aria-hidden="true">
      <GxIcon :name="icon" />
    </span>
    <div class="min-w-0">
      <div class="text-xs text-ink-500" data-test="stat-title">{{ title }}</div>
      <div class="truncate text-xl font-semibold" :title="value" data-test="stat-value">{{ value }}</div>
      <div v-if="sub" class="mt-0.5 truncate text-caption text-fg-muted" :title="sub" data-test="stat-sub">{{ sub }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { GxIcon, type GxIconName } from '@/components/icons'

defineProps<{ title: string; value: string; sub?: string; icon: GxIconName }>()
</script>
