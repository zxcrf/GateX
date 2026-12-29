<template>
  <Page>
    <!-- AIStack settings template (偏好设置 / 消息通知): a card with a title and subtitle, each switch a labelled form item
         (label above, the switch, its description under it) in a grid. A flip is saved at once, so there is no 保存 footer;
         the rows are 24px apart (antd's item margin) with nothing after the last one. -->
    <section class="gx-card p-4" data-test="settings-features">
      <CardHeader :title="t('platform.settings.title')" :subtitle="t('platform.settings.subtitle')" />
      <PanelError v-if="switches.error.value && !current" :message="switches.error.value" data-test="settings-error" @retry="switches.reload" />
      <GxSkeleton v-else-if="!current" height="120px" />
      <div v-else class="grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-3">
        <div
          v-for="key in SYSTEM_SWITCHES"
          :key="key"
          :data-test="`switch-${key}`"
          :data-locked="locked.has(key) ? 'true' : undefined"
          :title="locked.has(key) ? t('platform.settings.lockedByConfig') : undefined"
        >
          <label :for="`setting-${key}`" class="gx-form-label">{{ t(`platform.settings.switch.${key}`) }}</label>
          <div class="flex min-h-ctl items-center">
            <GxToggle
              :id="`setting-${key}`"
              :aria-describedby="`setting-${key}-desc`"
              :model-value="locked.has(key) ? false : current[key]"
              :disabled="locked.has(key) || saving.has(key)"
              @update:model-value="(v) => save(key, v)"
            />
          </div>
          <p :id="`setting-${key}-desc`" class="gx-form-help">
            {{ t(`platform.settings.desc.${key}`) }}<template v-if="locked.has(key)"><br />{{ t('platform.settings.lockedByConfig') }}</template>
          </p>
        </div>
      </div>
    </section>

    <!-- Call Trace (调用轨迹) sampling policy switch: all / abnormal / off -->
    <CallTraceSettingsCard />

    <!-- Prompt-Cache JSON key-order canonicalization settings -->
    <CanonicalizeToolArgsCard />

    <!-- AIStack puts 日志清理 on its settings page (ComputeSettings → CallLogRetentionSettings). -->
    <RequestLogRetentionCard />

    <!-- AIStack: 现场日志镜像 (LogMirrorSettings) -->
    <LogMirrorCard />

    <!-- 任务打标: the declared application headers and the sampled classification (tasktag). -->
    <TaskTagCard />

    <!-- The mail server upstream sends its e-mails through (the ops alert e-mails of 运维监控 · 告警设置). -->
    <SmtpCard />
  </Page>
</template>

<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { errorMessage } from '@/api/errors'
import { getSystemSwitches, setSystemSwitches, SYSTEM_SWITCHES, type SystemSwitches, type SystemSwitchKey } from '@/api/settings'
import { GxSkeleton, GxToggle, useToast } from '@/components/base'
import { CardHeader, Page } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useFeaturesStore } from '@/stores/features'
import PanelError from '@/views/dashboard/PanelError.vue'
import CallTraceSettingsCard from './CallTraceSettingsCard.vue'
import CanonicalizeToolArgsCard from './CanonicalizeToolArgsCard.vue'
import LogMirrorCard from './LogMirrorCard.vue'
import RequestLogRetentionCard from './RequestLogRetentionCard.vue'
import SmtpCard from './SmtpCard.vue'
import TaskTagCard from './TaskTagCard.vue'

/**
 * 系统设置 (platform administrator): the few upstream switches GateX needs now that the upstream console is
 * hidden (docs/gatex/six-items-plan.md §2). A switch is written on its own as soon as it is flipped
 * (PATCH /gatex/admin/settings with that key only), and only that key is taken from the answer: two flips in
 * quick succession can be answered out of order, and the older answer must not turn the other switch back.
 * A refused write leaves the switch as it was. A switch the server config overrides (`locked`) is shown off and
 * cannot be flipped. The menu and the pages that follow these switches read them again after a write.
 */
const { t } = useI18n()
const toast = useToast()
const features = useFeaturesStore()

const switches = useAsyncResource((signal) => getSystemSwitches(signal))
const current = ref<SystemSwitches | null>(null)
const locked = ref(new Set<SystemSwitchKey>())
watch(
  () => switches.data.value,
  (v) => {
    if (!v) return
    current.value = { ...v.values }
    locked.value = new Set(v.locked)
  },
  { immediate: true }
)
const saving = reactive(new Set<SystemSwitchKey>())

async function save(key: SystemSwitchKey, value: boolean): Promise<void> {
  if (saving.has(key) || locked.value.has(key) || !current.value) return
  saving.add(key)
  try {
    const res = await setSystemSwitches({ [key]: value })
    if (current.value) current.value = { ...current.value, [key]: res.values[key] }
    locked.value = new Set(res.locked)
    toast.success(t('platform.settings.saved'))
    void features.refreshAll()
  } catch (e) {
    toast.error(errorMessage(e, t('platform.settings.saveFailed')))
  } finally {
    saving.delete(key)
  }
}
</script>
