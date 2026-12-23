<template>
  <!--
    本期数据事实速览 (§6.2): the sentences businessBoardState.ts briefingLines() computes from the fields of the responses —
    the totals and their 环比, the calls and the average ask, the staffed members and their penetration, the peak day, the
    two reuse figures, the Top 5 share and the unnamed keys. Every line can be checked against a figure on the page; none
    says whether the usage is healthy, heavy or growing (§1.3).
  -->
  <section class="rounded-lg border border-border bg-surface p-4" data-test="board-briefing">
    <div class="flex flex-wrap items-start justify-between gap-2">
      <h3 class="gx-card-title flex items-center gap-2">
        <GxTag tone="brand">{{ t('businessBoard.brief.title') }}</GxTag>
      </h3>
      <GxButton size="sm" variant="text" data-test="brief-toggle" @click="open = !open">
        {{ open ? t('businessBoard.brief.collapse') : t('businessBoard.brief.expand') }}
      </GxButton>
    </div>
    <ul v-if="open" class="mt-2 space-y-1 text-body text-fg" data-test="brief-lines">
      <li v-for="(line, i) in lines" :key="i" class="flex gap-2">
        <span class="shrink-0 tabular-nums text-fg-muted" aria-hidden="true">{{ i + 1 }}.</span>
        <span>{{ line }}</span>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxTag } from '@/components/base'

defineProps<{ lines: string[] }>()

const { t } = useI18n()
/** Open at first: the sentences are the page's summary of the window, folded away is a click. */
const open = ref(true)
</script>
