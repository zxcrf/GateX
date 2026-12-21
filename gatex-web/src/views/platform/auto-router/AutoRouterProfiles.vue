<template>
  <section class="space-y-3" data-test="ar-profiles">
    <div class="flex items-start justify-between gap-3">
      <div class="min-w-0">
        <h3 class="gx-card-title">{{ t('autoRouter.topology.entriesTitle') }}</h3>
        <p class="gx-card-subtitle">{{ t('autoRouter.topology.entriesSubtitle') }}</p>
      </div>
      <GxButton
        variant="primary"
        size="sm"
        :disabled="atLimit"
        :title="atLimit ? t('autoRouter.drawer.profileLimit', { max: maxProfiles }) : undefined"
        data-test="ar-profile-create"
        @click="emit('create')"
      >
        <template #icon><GxIcon name="plus" /></template>
        {{ t('autoRouter.topology.create') }}
      </GxButton>
    </div>

    <p v-if="profiles.length === 0" class="rounded-lg border border-dashed border-border px-3 py-6 text-center text-caption text-fg-muted" data-test="ar-profiles-empty">
      {{ t('autoRouter.topology.entry.empty') }}
    </p>

    <ul v-else class="space-y-2">
      <li
        v-for="p in profiles"
        :key="p.id"
        :data-anchor="`entry-${p.id}`"
        data-test="ar-profile-row"
        :data-focused="p.id === focusId ? 'true' : 'false'"
        :class="[
          'cursor-pointer rounded-lg border bg-surface p-3 transition-colors',
          p.id === focusId ? 'border-brand-500 ring-1 ring-brand-500' : 'border-border hover:border-brand-300'
        ]"
        @click="emit('focus', p.id)"
      >
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <div class="flex min-w-0 flex-wrap items-center gap-1.5">
              <span class="truncate font-medium text-fg">{{ p.label || p.id }}</span>
              <GxTag :tone="p.builtin ? 'brand' : 'neutral'" data-test="ar-profile-kind">{{ kindText(p) }}</GxTag>
              <GxTag v-if="!p.enabled" tone="warning">{{ t('autoRouter.topology.entry.disabledTag') }}</GxTag>
            </div>
            <code class="block font-mono text-caption text-fg-muted" data-test="ar-profile-id">{{ p.model_name }}</code>
          </div>
          <GxTag :tone="modeTone(p)" data-test="ar-profile-mode-tag">{{ modeText(p) }}</GxTag>
        </div>

        <p v-if="p.description && !isPreset(p)" class="mt-1.5 line-clamp-2 text-caption text-fg-muted">{{ p.description }}</p>
        <p class="mt-1 text-caption text-fg-muted" data-test="ar-profile-rule">{{ ruleText(p) }}</p>

        <div class="mt-2.5 flex flex-wrap items-center gap-1.5" @click.stop>
          <GxButton variant="text" size="sm" data-test="ar-profile-edit" @click="emit('edit', p)">
            {{ t('autoRouter.topology.entry.edit') }}
          </GxButton>
          <GxButton
            v-if="canSwitchShadow(p)"
            variant="text"
            size="sm"
            data-test="ar-profile-switch-shadow"
            @click="emit('switch-shadow', p)"
          >
            {{ t('autoRouter.topology.entry.switchShadow') }}
          </GxButton>
          <GxButton
            v-if="canSwitchActive(p)"
            variant="text"
            size="sm"
            data-test="ar-profile-switch-active"
            @click="emit('switch-active', p)"
          >
            {{ t('autoRouter.topology.entry.switchActive') }}
          </GxButton>
          <GxButton
            variant="text"
            size="sm"
            :disabled="p.builtin"
            :title="p.builtin ? t('autoRouter.topology.entry.deleteBlockedBuiltin') : undefined"
            :aria-label="t('autoRouter.topology.entry.delete')"
            data-test="ar-profile-delete"
            @click="pendingDelete = p"
          >
            <template #icon><GxIcon name="trash" /></template>
          </GxButton>
          <GxToggle
            class="ml-auto"
            :model-value="p.enabled"
            :disabled="p.builtin"
            :title="p.builtin ? t('autoRouter.topology.entry.disableBlockedBuiltin') : undefined"
            :aria-label="`${p.model_name} ${t('autoRouter.topology.entry.enabled')}`"
            data-test="ar-profile-enabled"
            @update:model-value="(v) => emit('toggle', p.id, v)"
          />
        </div>
      </li>
    </ul>
  </section>

  <GxModal :show="!!pendingDelete" :title="t('autoRouter.topology.entry.deleteTitle')" size="sm" @close="pendingDelete = null">
    <p class="text-body text-ink-600">
      {{ t('autoRouter.topology.entry.deleteMessage', { name: pendingDelete ? pendingDelete.label || pendingDelete.model_name : '' }) }}
    </p>
    <template #footer>
      <GxButton @click="pendingDelete = null">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="danger" data-test="ar-confirm-delete" @click="confirmDelete">{{ t('autoRouter.topology.entry.delete') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { effectiveProfileMode, type AutoRouterConfig, type Profile } from '@/api/autoRouter'
import { GxButton, GxModal, GxTag, GxToggle } from '@/components/base'
import { GxIcon } from '@/components/icons'

/**
 * 左列 · 一级路由（对外入口）：卡片列表，点击聚焦；卡片内提供编辑规则、切影子/转正式、启用开关与删除。
 */
const props = defineProps<{
  profiles: Profile[]
  /** The draft with the effective global mode (force_off folded into off). */
  config: AutoRouterConfig
  focusId: string
  maxProfiles: number
}>()

const emit = defineEmits<{
  (e: 'focus', id: string): void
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

/** The backend's built-in fixed-tier shortcuts (known by id, not by a preset- prefix). */
const PRESET_IDS = new Set(['eco', 'balanced', 'quality'])

function kindText(p: Profile): string {
  if (p.builtin) return t('autoRouter.topology.entry.kind.main')
  if (isPreset(p)) return t('autoRouter.topology.entry.kind.preset')
  return t('autoRouter.topology.entry.kind.custom')
}

/** Preset entries already say their fixed tier in the rule line; their description would repeat it. */
function isPreset(p: Profile): boolean {
  return !p.builtin && PRESET_IDS.has(p.id)
}

function ruleText(p: Profile): string {
  if (p.routing_mode === 'fixed') {
    return t('autoRouter.topology.entry.ruleFixed', { tier: tierLabel(p.fixed_tier || 'balanced') })
  }
  return t('autoRouter.topology.entry.ruleDynamic', {
    min: tierLabel(p.min_tier || 'eco'),
    max: tierLabel(p.max_tier || 'quality')
  })
}

function modeText(p: Profile): string {
  if (!p.enabled) return t('autoRouter.topology.entry.status.disabled')
  if (props.config.mode === 'off') return t('autoRouter.topology.entry.status.off')
  const eff = effectiveProfileMode(props.config, p)
  if (eff === 'active') return t('autoRouter.topology.entry.status.active')
  if (eff === 'shadow') {
    return p.mode === 'shadow' ? t('autoRouter.topology.entry.status.shadowLocal') : t('autoRouter.topology.entry.status.shadowGlobal')
  }
  return t('autoRouter.topology.entry.status.off')
}

function modeTone(p: Profile): 'neutral' | 'success' | 'brand' | 'warning' {
  if (!p.enabled || props.config.mode === 'off') return 'neutral'
  const eff = effectiveProfileMode(props.config, p)
  if (eff === 'active') return 'success'
  if (eff === 'shadow') return 'warning'
  return 'neutral'
}

/** 切影子: only when the global mode is active and this entry is currently served. */
function canSwitchShadow(p: Profile): boolean {
  return props.config.mode === 'active' && p.enabled && effectiveProfileMode(props.config, p) === 'active'
}

/** 转正式: whenever this entry is effectively in shadow (local shadow or following the global shadow). */
function canSwitchActive(p: Profile): boolean {
  return p.enabled && effectiveProfileMode(props.config, p) === 'shadow'
}

function confirmDelete(): void {
  const target = pendingDelete.value
  pendingDelete.value = null
  if (target) emit('delete', target.id)
}
</script>
