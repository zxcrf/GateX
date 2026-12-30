<template>
  <GxModal
    :show="show"
    :title="t('qos.guide.title')"
    size="xl"
    @close="emit('close')"
  >
    <div class="space-y-4" data-test="qos-guide-modal">
      <div ref="tabsRef" role="tablist" class="gx-tabs gx-tabs-sm gx-tabs-ink-mode" :aria-label="t('qos.guide.title')" data-test="qos-guide-tabs">
        <button
          v-for="opt in tabOptions"
          :key="opt.value"
          type="button"
          role="tab"
          :aria-selected="tab === opt.value"
          :data-value="opt.value"
          :class="['gx-tab font-medium transition-colors', tab === opt.value && 'is-selected']"
          @click="tab = opt.value"
        >
          {{ opt.label }}
        </button>
        <span class="gx-tabs-ink" aria-hidden="true" />
      </div>

      <div v-if="tab === 'setup'" class="space-y-4" data-test="qos-guide-setup">
        <GxAlert type="info">
          <p class="font-medium text-fg">{{ t('qos.guide.introTitle') }}</p>
          <p class="mt-0.5 text-caption text-fg-muted">{{ t('qos.guide.introDesc') }}</p>
        </GxAlert>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <article
            v-for="step in steps"
            :key="step.num"
            class="rounded-lg border border-border bg-surface-2/60 p-3.5"
          >
            <div class="flex items-center gap-2">
              <span class="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-brand-600 text-caption font-semibold text-white">
                {{ step.num }}
              </span>
              <h4 class="text-body font-medium text-fg">{{ step.title }}</h4>
            </div>
            <p class="mt-2 text-caption leading-relaxed text-fg-muted">{{ step.desc }}</p>
          </article>
        </div>

        <section class="space-y-2">
          <h4 class="text-body font-medium text-fg">{{ t('qos.guide.scenarioTitle') }}</h4>
          <div class="overflow-x-auto rounded-lg border border-border">
            <table class="gx-table w-full border-collapse text-left text-caption">
              <thead class="bg-surface-2 text-fg-muted">
                <tr>
                  <th class="px-3 py-2 font-medium">业务场景</th>
                  <th class="px-3 py-2 font-medium">等级</th>
                  <th class="px-3 py-2 font-medium">建议保底</th>
                  <th class="px-3 py-2 font-medium">满额处理</th>
                  <th class="px-3 py-2 font-medium">参考倍率</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border bg-surface text-fg">
                <tr v-for="row in scenarios" :key="row.scene">
                  <td class="px-3 py-2 font-medium">{{ row.scene }}</td>
                  <td class="px-3 py-2"><GxTag tone="brand">{{ row.priority }}</GxTag></td>
                  <td class="px-3 py-2 text-fg-muted">{{ row.reserve }}</td>
                  <td class="px-3 py-2 text-fg-muted">{{ row.wait }}</td>
                  <td class="px-3 py-2 tabular-nums">{{ row.billing }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p class="text-caption text-fg-muted" data-test="qos-guide-scenario-note">{{ t('qos.guide.scenarioNote') }}</p>
        </section>
      </div>

      <div v-else class="space-y-4" data-test="qos-rules-cards">
        <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
          <article
            v-for="p in principles"
            :key="p.title"
            class="rounded-lg border border-border bg-surface p-3.5"
          >
            <h4 class="text-body font-medium text-fg">{{ p.title }}</h4>
            <p class="mt-1.5 text-caption leading-relaxed text-fg-muted">{{ p.desc }}</p>
          </article>
        </div>

        <section class="space-y-2">
          <h4 class="text-body font-medium text-fg">{{ t('qos.guide.troubleTitle') }}</h4>
          <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <div
              v-for="item in troubles"
              :key="item.code"
              class="rounded-lg border border-border bg-surface-2/60 p-3"
            >
              <span class="inline-block rounded bg-warning-50 px-1.5 py-0.5 text-caption font-medium text-warning-700">
                {{ item.code }}
              </span>
              <p class="mt-1.5 text-caption leading-relaxed text-fg-muted">{{ item.desc }}</p>
            </div>
          </div>
        </section>
      </div>
    </div>

    <template #footer>
      <GxButton variant="primary" @click="emit('close')">{{ t('common.close') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxAlert, GxButton, GxModal, GxTag } from '@/components/base'
import { useTabsInk } from '@/composables/useTabsInk'

interface Props {
  show: boolean
  initialTab?: 'setup' | 'principles'
}

const props = withDefaults(defineProps<Props>(), { initialTab: 'setup' })
const emit = defineEmits<{ (e: 'close'): void }>()

const { t, tm } = useI18n()
const tab = ref<'setup' | 'principles'>(props.initialTab)
const tabsRef = ref<HTMLElement | null>(null)
useTabsInk(tabsRef, [tab])

watch(
  () => props.show,
  (open) => {
    if (open) tab.value = props.initialTab
  }
)

const tabOptions = computed<Array<{ value: 'setup' | 'principles'; label: string }>>(() => [
  { value: 'setup', label: t('qos.guide.tabSetup') },
  { value: 'principles', label: t('qos.guide.tabPrinciples') }
])

const steps = computed(() => (tm('qos.guide.steps') as Array<{ num: string; title: string; desc: string }>) ?? [])
const scenarios = computed(() => (tm('qos.guide.scenarios') as Array<{ scene: string; priority: string; reserve: string; wait: string; billing: string }>) ?? [])
const principles = computed(() => (tm('qos.guide.principles') as Array<{ title: string; desc: string }>) ?? [])
const troubles = computed(() => (tm('qos.guide.troubles') as Array<{ code: string; desc: string }>) ?? [])
</script>
