<template>
  <section class="gx-card space-y-4 p-4" data-test="ar-profiles">
    <CardHeader :title="t('autoRouter.layer1.title')" :subtitle="t('autoRouter.layer1.help')" class="!mb-0">
      <template #action>
        <GxButton
          variant="primary"
          :disabled="atLimit"
          :title="atLimit ? t('autoRouter.form.profileLimit', { max: maxProfiles }) : undefined"
          data-test="ar-profile-create"
          @click="emit('create')"
        >
          <template #icon><GxIcon name="plus" /></template>
          {{ t('autoRouter.action.addProfile') }}
        </GxButton>
      </template>
    </CardHeader>

    <div class="gx-table-frame overflow-x-auto">
      <table class="gx-table">
        <thead>
          <tr>
            <th class="text-left">{{ t('autoRouter.layer1.col.policy') }}</th>
            <th class="text-left">{{ t('autoRouter.layer1.col.mode') }}</th>
            <th class="text-left">{{ t('autoRouter.layer1.col.range') }}</th>
            <th class="text-left">{{ t('autoRouter.layer1.col.flags') }}</th>
            <th class="text-left">{{ t('autoRouter.layer1.col.enabled') }}</th>
            <th class="text-right">{{ t('common.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="profiles.length === 0">
            <td colspan="6" class="py-8 text-center text-fg-muted" data-test="ar-profiles-empty">{{ t('autoRouter.layer1.empty') }}</td>
          </tr>
          <tr v-for="p in profiles" :key="p.id" data-test="ar-profile-row">
            <td>
              <div class="flex min-w-0 items-center gap-2">
                <span class="truncate font-medium text-fg">{{ p.label || p.id }}</span>
                <GxTag v-if="p.builtin" tone="brand">{{ t('autoRouter.layer1.builtinTag') }}</GxTag>
                <GxTag v-if="!p.enabled" tone="warning">{{ t('autoRouter.layer1.disabledTag') }}</GxTag>
              </div>
              <code class="block font-mono text-caption text-fg-muted" data-test="ar-profile-id">{{ p.model_name }}</code>
            </td>

            <td>
              <GxTag tone="neutral">{{ t(`autoRouter.layer1.mode.${p.routing_mode}`) }}</GxTag>
            </td>

            <td class="whitespace-nowrap text-caption text-fg-muted">{{ rangeText(p) }}</td>

            <td>
              <div v-if="p.sticky || p.tool_error_upgrade" class="flex flex-wrap gap-1">
                <GxTag v-if="p.sticky" tone="neutral">{{ t('autoRouter.layer1.flags.sticky') }}</GxTag>
                <GxTag v-if="p.tool_error_upgrade" tone="neutral">{{ t('autoRouter.layer1.flags.escalation') }}</GxTag>
              </div>
              <span v-else class="text-caption text-fg-muted">—</span>
            </td>

            <td>
              <GxToggle
                :model-value="p.enabled"
                :disabled="p.builtin"
                :title="p.builtin ? t('autoRouter.layer1.disableBlockedBuiltin') : undefined"
                :aria-label="`${p.model_name} ${t('autoRouter.form.enabled')}`"
                data-test="ar-profile-enabled"
                @update:model-value="(v) => emit('toggle', p.id, v)"
              />
            </td>

            <td class="whitespace-nowrap text-right">
              <GxButton
                variant="text"
                size="sm"
                :aria-label="t('autoRouter.action.editProfile')"
                data-test="ar-profile-edit"
                @click="emit('edit', p)"
              >
                <template #icon><GxIcon name="pencil" /></template>
              </GxButton>
              <GxButton
                variant="text"
                size="sm"
                :disabled="p.builtin"
                :title="p.builtin ? t('autoRouter.layer1.deleteBlockedBuiltin') : undefined"
                :aria-label="t('autoRouter.action.deleteProfile')"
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

  <GxModal :show="!!pendingDelete" :title="t('autoRouter.layer1.deleteTitle')" size="sm" @close="pendingDelete = null">
    <p class="text-body text-ink-600">
      {{ t('autoRouter.layer1.deleteMessage', { name: pendingDelete ? pendingDelete.label || pendingDelete.model_name : '' }) }}
    </p>
    <template #footer>
      <GxButton @click="pendingDelete = null">{{ t('common.cancel') }}</GxButton>
      <GxButton variant="danger" data-test="ar-confirm-delete" @click="confirmDelete">{{ t('autoRouter.action.deleteProfile') }}</GxButton>
    </template>
  </GxModal>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Profile } from '@/api/autoRouter'
import { GxButton, GxModal, GxTag, GxToggle } from '@/components/base'
import { CardHeader } from '@/components/house'
import { GxIcon } from '@/components/icons'

/**
 * 第一层 · 路由策略列表：一条策略一行（虚拟模型名 / 分档方式 / 档位范围 / 特性 / 启用开关 / 操作）。
 * 列表本身不落库，改动交给页面写进草稿，由顶部保存按钮统一提交。
 */
const props = defineProps<{ profiles: Profile[]; maxProfiles: number }>()

const emit = defineEmits<{
  (e: 'create'): void
  (e: 'edit', profile: Profile): void
  (e: 'toggle', id: string, enabled: boolean): void
  (e: 'delete', id: string): void
}>()

const { t } = useI18n()

const pendingDelete = ref<Profile | null>(null)

const atLimit = computed(() => props.profiles.length >= props.maxProfiles)

const tierLabel = (tier: string): string => t(`autoRouter.layer2.tier.${tier}`)

function rangeText(p: Profile): string {
  if (p.routing_mode === 'fixed') {
    return t('autoRouter.layer1.fixedAt', { tier: tierLabel(p.fixed_tier || 'balanced') })
  }
  return t('autoRouter.layer1.range', { min: tierLabel(p.min_tier || 'eco'), max: tierLabel(p.max_tier || 'quality') })
}

function confirmDelete(): void {
  const target = pendingDelete.value
  pendingDelete.value = null
  if (target) emit('delete', target.id)
}
</script>
