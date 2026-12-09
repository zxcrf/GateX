<template>
  <section :aria-label="title" class="rounded-lg border border-border bg-surface shadow-card">
    <div class="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
      <div class="inline-flex min-w-0 items-center gap-2">
        <span aria-hidden="true" class="h-3.5 w-[3px] shrink-0 rounded-sm bg-brand-500"></span>
        <h3 class="m-0 text-emphasis font-semibold text-fg">{{ title }}</h3>
        <GxTooltip v-if="help" :content="help">
          <template #trigger>
            <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
          </template>
        </GxTooltip>
      </div>
      <div v-if="$slots.extra" class="flex flex-wrap items-center gap-2">
        <slot name="extra" />
      </div>
    </div>
    <div v-if="!collapsed && $slots.default" :class="['border-t border-border p-4', bodyHidden && 'hidden']">
      <slot />
    </div>
  </section>
</template>

<script setup lang="ts">
import { GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'

/**
 * 抽屉内的一级视觉分组卡片：白底卡片 + 左侧主题竖条标题栏 + 发丝分割线。
 */
withDefaults(
  defineProps<{
    title: string
    help?: string
    collapsed?: boolean
    bodyHidden?: boolean
  }>(),
  { help: undefined, collapsed: false, bodyHidden: false }
)
</script>
