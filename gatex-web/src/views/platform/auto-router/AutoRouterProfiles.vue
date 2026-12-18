<template>
  <section id="ar-step-3" class="gx-card space-y-4 p-4" data-test="ar-profiles">
    <CardHeader :title="t('autoRouter.step3.title')" :subtitle="t('autoRouter.step3.subtitle')" class="!mb-0">
      <template #action>
        <GxButton
          variant="primary"
          :disabled="atLimit"
          :title="atLimit ? t('autoRouter.drawer.profileLimit', { max: maxProfiles }) : undefined"
          data-test="ar-profile-create"
          @click="emit('create')"
        >
          <template #icon><GxIcon name="plus" /></template>
          {{ t('autoRouter.step3.create') }}
        </GxButton>
      </template>
    </CardHeader>

    <p class="rounded-lg border border-border bg-surface-2 px-3 py-2 text-caption text-fg-muted" data-test="ar-relation">
      {{ t('autoRouter.step3.relation') }}
    </p>

    <div class="gx-table-frame overflow-x-auto">
      <table class="gx-table">
        <thead>
          <tr>
            <th class="text-left">{{ t('autoRouter.step3.col.entry') }}</th>
            <th class="text-left">{{ t('autoRouter.step3.col.mode') }}</th>
            <th class="text-left">{{ t('autoRouter.step3.col.range') }}</th>
            <th class="text-left">{{ t('autoRouter.step3.col.flags') }}</th>
            <th class="text-left">{{ t('autoRouter.step3.col.enabled') }}</th>
            <th class="text-right">{{ t('autoRouter.step3.col.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="profiles.length === 0">
            <td colspan="6" class="py-8 text-center text-fg-muted" data-test="ar-profiles-empty">{{ t('autoRouter.step3.empty') }}</td>
          </tr>
          <tr v-for="p in profiles" :key="p.id" data-test="ar-profile-row">
            <td>
              <div class="flex min-w-0 items-center gap-2">
                <span class="truncate font-medium text-fg">{{ p.label || p.id }}</span>
                <GxTag :tone="p.builtin ? 'brand' : 'neutral'" data-test="ar-profile-kind">{{ kindText(p) }}</GxTag>
                <GxTag v-if="!p.enabled" tone="warning">{{ t('autoRouter.step3.disabledTag') }}</GxTag>
              </div>
              <code class="block font-mono text-caption text-fg-muted" data-test="ar-profile-id">{{ p.model_name }}</code>
            </td>

            <td data-test="ar-profile-mode">
              <div class="flex flex-wrap items-center gap-1.5">
                <GxTag :tone="modeTone(p)" data-test="ar-profile-mode-tag">{{ modeText(p) }}</GxTag>
                <span v-if="fallbackText(p)" class="text-caption text-fg-muted" data-test="ar-profile-fallback">{{ fallbackText(p) }}</span>
              </div>
            </td>

            <td class="whitespace-nowrap text-caption text-fg-muted">{{ rangeText(p) }}</td>

            <td>
              <div v-if="p.sticky || p.tool_error_upgrade" class="flex flex-wrap gap-1">
                <GxTag v-if="p.sticky" tone="neutral">{{ t('autoRouter.step3.flags.sticky') }}</GxTag>
                <GxTag v-if="p.tool_error_upgrade" tone="neutral">{{ t('autoRouter.step3.flags.escalation') }}</GxTag>
              </div>
              <span v-else class="text-caption text-fg-muted">—</span>
            </td>

            <td>
              <GxToggle
                :model-value="p.enabled"
                :disabled="p.builtin"
                :title="p.builtin ? t('autoRouter.step3.disableBlockedBuiltin') : undefined"
                :aria-label="`${p.model_name} ${t('autoRouter.drawer.enabled')}`"
                data-test="ar-profile-enabled"
                @update:model-value="(v) => emit('toggle', p.id, v)"
              />
            </td>

            <td class="whitespace-nowrap text-right">
              <GxButton
                v-if="canSwitchShadow(p)"
                variant="text"
                size="sm"
                data-test="ar-profile-switch-shadow"
                @click="emit('switch-shadow', p)"
              >
                {{ t('autoRouter.step3.switchShadow') }}
              </GxButton>
              <GxButton
                v-if="canSwitchActive(p)"
                variant="text"
                size="sm"
                data-test="ar-profile-switch-active"
                @click="emit('switch-active', p)"
              >
                {{ t('autoRouter.step3.switchActive') }}
              </GxButton>
              <GxButton
                variant="text"
                size="sm"
                :aria-label="t('autoRouter.step3.edit')"
                data-test="ar-profile-edit"
                @click="emit('edit', p)"
              >
                <template #icon><GxIcon name="pencil" /></template>
              </GxButton>
              <GxButton
                variant="text"
                size="sm"
                :disabled="p.builtin"
                :title="p.builtin ? t('autoRouter.step3.deleteBlockedBuiltin') : undefined"
                :aria-label="t('autoRouter.step3.delete')"
                data-test="ar-profile-delete"
                @click="pendingDelete = p"
              >
                <template #icon><GxIcon name="trash" /></template>
              </GxButton>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <GxModal :show="!!pendingDelete" :title="t('autoRouter.step3.deleteTitle')" size="sm" @close="pendingDelete = null">
    <p class="text-body text-ink-600">
      {{ t('autoRouter.step3.deleteMessage', { name: pendingDelete ? pendingDelete.label || pendingDelete.model_name : '' }) }}
    </p>
    <template #footer>
      <GxButton @click="pendingDelete = null">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="danger" data-test="ar-confirm-delete" @click="confirmDelete">{{ t('autoRouter.step3.delete') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { effectiveProfileMode, effectiveShadowFallback, type AutoRouterConfig, type Profile } from '@/api/autoRouter'
import { GxButton, GxModal, GxTag, GxToggle } from '@/components/base'
import { CardHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'

/**
 * 步骤 3 · 对外路由入口：一条入口一行（入口 / 生效方式 / 档位范围 / 特性 / 启用 / 操作）。
 * 「生效方式」直接展示最终态，并提供一键「切影子 / 转正式」；改动交给页面写进草稿。
 */
const props = defineProps<{
  profiles: Profile[]
  config: AutoRouterConfig
  maxProfiles: number
}>()

const emit = defineEmits<{
  (e: 'create'): void
  (e: 'edit', profile: Profile): void
  (e: 'toggle', id: string, enabled: boolean): void
  (e: 'delete', id: string): void
  (e: 'switch-shadow', profile: Profile): void
  (e: 'switch-active', profile: Profile): void
}>()

const { t } = useI18n()

const pendingDelete = ref<Profile | null>(null)

const atLimit = computed(() => props.profiles.length >= props.maxProfiles)

const tierLabel = (tier: string): string => t(`autoRouter.step1.tier.${tier}`)

function rangeText(p: Profile): string {
  if (p.routing_mode === 'fixed') {
    return t('autoRouter.step3.fixedAt', { tier: tierLabel(p.fixed_tier || 'balanced') })
  }
  return t('autoRouter.step3.range', { min: tierLabel(p.min_tier || 'eco'), max: tierLabel(p.max_tier || 'quality') })
}

function kindText(p: Profile): string {
  if (p.builtin) return t('autoRouter.step3.kind.main')
  if (p.id.startsWith('preset-')) return t('autoRouter.step3.kind.preset')
  return t('autoRouter.step3.kind.custom')
}

function modeText(p: Profile): string {
  if (!p.enabled) return t('autoRouter.step3.mode.disabled')
  if (props.config.mode === 'off') return t('autoRouter.step3.mode.off')
  const eff = effectiveProfileMode(props.config, p)
  if (eff === 'active') return t('autoRouter.step3.mode.active')
  if (eff === 'shadow') {
    return p.mode === 'shadow' ? t('autoRouter.step3.mode.shadowLocal') : t('autoRouter.step3.mode.shadowGlobal')
  }
  return t('autoRouter.step3.mode.off')
}

function modeTone(p: Profile): 'neutral' | 'success' | 'brand' | 'warning' {
  if (!p.enabled || props.config.mode === 'off') return 'neutral'
  const eff = effectiveProfileMode(props.config, p)
  if (eff === 'active') return 'success'
  if (eff === 'shadow') return 'brand'
  return 'neutral'
}

function fallbackText(p: Profile): string {
  if (!p.enabled || props.config.mode === 'off') return ''
  if (effectiveProfileMode(props.config, p) !== 'shadow') return ''
  const fb = effectiveShadowFallback(props.config, p)
  if (!fb) return t('autoRouter.step3.shadowFallbackGlobal')
  return t('autoRouter.step3.shadowFallback', { model: fb })
}

/** 切影子: only when the global mode is active and this entry is currently served. */
function canSwitchShadow(p: Profile): boolean {
  return props.config.mode === 'active' && p.enabled && effectiveProfileMode(props.config, p) === 'active'
}

/** 转正式: only when this entry is explicitly in local shadow. */
function canSwitchActive(p: Profile): boolean {
  return p.enabled && props.config.mode !== 'off' && p.mode === 'shadow'
}

function confirmDelete(): void {
  const target = pendingDelete.value
  pendingDelete.value = null
  if (target) emit('delete', target.id)
}
</script>
