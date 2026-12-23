<template>
  <div class="grid grid-cols-1 gap-3" data-test="ar-tierpools">
    <div
      v-for="tier in TIERS"
      :key="tier"
      :data-anchor="`tier-${tier}`"
      :data-test="`ar-pool-${tier}`"
      :data-hit="hitTiers.includes(tier) ? 'true' : 'false'"
      :class="[
        'flex min-w-0 flex-col rounded-lg border p-3 transition-opacity',
        isOverridden(tier) ? 'bg-surface' : 'bg-surface-2',
        hitTiers.includes(tier)
          ? (previewMode ? 'border-dashed border-brand-400' : 'border-brand-400 ring-1 ring-brand-400')
          : 'border-border',
        dimmed || !hitTiers.includes(tier) ? 'opacity-60' : ''
      ]"
    >
      <div class="mb-2 space-y-1">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex flex-wrap items-baseline gap-x-1.5">
            <h4 class="text-body font-medium text-fg">{{ t(`autoRouter.step1.tier.${tier}`) }}</h4>
            <span class="font-mono text-caption text-fg-muted">{{ tier }}</span>
          </div>
          <GxButton
            v-if="isOverridden(tier)"
            variant="text"
            size="sm"
            data-test="ar-pool-clear-override"
            @click="emit('clear-override', tier)"
          >
            {{ t('autoRouter.topology.clearOverride') }}
          </GxButton>
        </div>
        <p class="text-caption text-fg-muted">{{ t(`autoRouter.step1.tierHint.${tier}`) }}</p>
        <div class="flex flex-wrap items-center gap-1.5">
          <GxTag v-if="!dimmed" :tone="hitTiers.includes(tier) ? (previewMode ? 'neutral' : 'brand') : 'neutral'" data-test="ar-pool-state">
            {{
              hitTiers.includes(tier)
                ? (previewMode
                  ? t('autoRouter.topology.previewHit')
                  : shadowMode
                    ? t('autoRouter.topology.shadowHit')
                    : t('autoRouter.topology.hit'))
                : t('autoRouter.topology.miss')
            }}
          </GxTag>
          <GxTag v-if="isOverridden(tier)" tone="brand" data-test="ar-pool-override">
            {{ t('autoRouter.topology.overrideBadge') }}
          </GxTag>
          <GxTag v-else tone="neutral">
            {{ t('autoRouter.topology.reuseGlobalBadge') }}
          </GxTag>
        </div>
      </div>

      <p class="mb-2 text-caption text-fg-muted">{{ t('autoRouter.step1.dragHint') }}</p>

      <ol v-if="poolOf(tier).length" class="space-y-1.5">
        <li
          v-for="(code, index) in poolOf(tier)"
          :key="code"
          draggable="true"
          data-test="ar-pool-row"
          class="relative flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-border bg-surface px-2 py-1.5 transition-colors"
          :class="[
            // A ring, not a tinted box: the design system keeps status colours out of page frames.
            dropLine(tier, index) && 'ring-1 ring-brand-500',
            drag.tier === tier && drag.from === index && 'opacity-50'
          ]"
          @dragstart="onDragStart(tier, index, $event)"
          @dragover="onDragOver(tier, index, $event)"
          @drop="onDrop(tier, index, $event)"
          @dragend="onDragEnd"
        >
          <span
            v-if="dropLine(tier, index) === 'top'"
            class="pointer-events-none absolute inset-x-1 -top-[3px] h-[3px] rounded-full bg-brand-500"
            aria-hidden="true"
          />
          <span
            v-if="dropLine(tier, index) === 'bottom'"
            class="pointer-events-none absolute inset-x-1 -bottom-[3px] h-[3px] rounded-full bg-brand-500"
            aria-hidden="true"
          />

          <span class="w-4 shrink-0 text-caption tabular-nums text-fg-muted">{{ index + 1 }}</span>
          <code class="min-w-0 flex-1 basis-24 break-all font-mono text-caption text-fg" data-test="ar-pool-code">{{ code }}</code>

          <GxTooltip v-if="protocolsOf(code)" :content="t('autoRouter.step1.protocolHint')" class="!ml-0 shrink-0">
            <template #trigger>
              <GxTag tone="neutral" class="cursor-help font-mono">{{ protocolsOf(code) }}</GxTag>
            </template>
          </GxTooltip>

          <div class="ml-auto flex shrink-0 items-center gap-0.5">
            <GxButton
              variant="text"
              size="sm"
              :disabled="index === 0"
              :aria-label="t('autoRouter.action.moveUp')"
              data-test="ar-move-up"
              @click="move(tier, index, index - 1)"
            >
              <template #icon><GxIcon name="chevronUp" /></template>
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              :disabled="index === poolOf(tier).length - 1"
              :aria-label="t('autoRouter.action.moveDown')"
              data-test="ar-move-down"
              @click="move(tier, index, index + 1)"
            >
              <template #icon><GxIcon name="chevronDown" /></template>
            </GxButton>
            <GxButton
              variant="text"
              size="sm"
              :aria-label="t('autoRouter.action.remove')"
              data-test="ar-remove"
              @click="remove(tier, index)"
            >
              <template #icon><GxIcon name="trash" /></template>
            </GxButton>
          </div>

          <p v-if="!known(code)" class="w-full pl-6 text-caption text-warning-600" data-test="ar-pool-unknown">
            {{ t('autoRouter.step1.unknownModel') }}
          </p>
        </li>
      </ol>

      <div
        v-else
        class="rounded-md border border-dashed border-border px-3 py-6 text-center text-caption text-fg-muted"
        data-test="ar-pool-empty"
      >
        {{ t('autoRouter.step1.empty') }}
      </div>

      <div class="mt-2">
        <GxSelect
          :model-value="''"
          :options="addOptions(tier)"
          :placeholder="t('autoRouter.action.addModel')"
          :disabled="poolOf(tier).length >= maxPoolModels"
          :searchable="true"
          :aria-label="`${t('autoRouter.action.addModel')} · ${t(`autoRouter.step1.tier.${tier}`)}`"
          :data-test="`ar-pool-add-${tier}`"
          @update:model-value="(v) => addModel(tier, v)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { AUTO_ROUTER_LIMITS, TIERS, type CatalogModel, type Tier } from '@/api/autoRouter'
import { GxButton, GxSelect, GxTag, GxTooltip } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { catalogLabel } from './catalog'

/**
 * 右列 · 三档模型池：每档按顺序尝试候选模型。排序有两条路 —— 原生 HTML5 拖拽（同档位内重排）
 * 与上移 / 下移按钮（键盘可达）。命中/未命中、影子演习、局部覆写由聚焦入口决定。
 */
const props = defineProps<{
  pools: Partial<Record<Tier, string[]>>
  /** Per-tier local override pools for the focused entry; non-empty replaces the global pool shown and edited. */
  overrides?: Partial<Record<Tier, string[]>>
  catalog: CatalogModel[]
  /** Tiers the focused entry can hit. */
  hitTiers: Tier[]
  /** The master switch is off or the focused entry is disabled: show dashed preview hits without dimming hit tiers. */
  previewMode?: boolean
  /** Dim every pool unconditionally. */
  dimmed: boolean
  /** The focused entry is in shadow: hit tiers are labelled as a shadow exercise. */
  shadowMode: boolean
  /** Tiers where the focused entry has a local tier_overrides pool. */
  overrideTiers: Tier[]
}>()

const emit = defineEmits<{
  (e: 'update:pools', pools: Partial<Record<Tier, string[]>>): void
  (e: 'update:override', tier: Tier, models: string[]): void
  (e: 'clear-override', tier: Tier): void
}>()

const { t } = useI18n()

const maxPoolModels = AUTO_ROUTER_LIMITS.maxPoolModels

const byCode = computed(() => new Map(props.catalog.map((m) => [m.code, m])))

/** The drag in flight: which tier, from which row, over which row. */
const drag = reactive<{ tier: Tier | ''; from: number; over: number }>({ tier: '', from: -1, over: -1 })

const isOverridden = (tier: Tier): boolean =>
  (props.overrides?.[tier]?.length ?? 0) > 0 || props.overrideTiers.includes(tier)

const poolOf = (tier: Tier): string[] => {
  const ov = props.overrides?.[tier]
  if (ov && ov.length > 0) return ov
  return props.pools[tier] ?? []
}

function protocolsOf(code: string): string {
  return (byCode.value.get(code)?.supported_protocols ?? []).join('+')
}

function known(code: string): boolean {
  return byCode.value.has(code)
}

function labelOf(m: CatalogModel): string {
  return catalogLabel(m)
}

/** Only the models this tier does not hold yet. */
function addOptions(tier: Tier): Array<{ value: string; label: string }> {
  const held = poolOf(tier)
  return props.catalog
    .filter((m) => !held.includes(m.code))
    .map((m) => ({ value: m.code, label: labelOf(m) }))
}

function commit(tier: Tier, models: string[]): void {
  if (isOverridden(tier)) emit('update:override', tier, models)
  else emit('update:pools', { ...props.pools, [tier]: models })
}

function addModel(tier: Tier, value: string | number | boolean | null): void {
  const code = typeof value === 'string' ? value : ''
  const pool = poolOf(tier)
  if (!code || pool.includes(code) || pool.length >= maxPoolModels) return
  commit(tier, [...pool, code])
}

function remove(tier: Tier, index: number): void {
  const pool = [...poolOf(tier)]
  if (index < 0 || index >= pool.length) return
  pool.splice(index, 1)
  commit(tier, pool)
}

function move(tier: Tier, from: number, to: number): void {
  const pool = [...poolOf(tier)]
  if (from < 0 || from >= pool.length || to < 0 || to >= pool.length || from === to) return
  const [item] = pool.splice(from, 1)
  pool.splice(to, 0, item)
  commit(tier, pool)
}

function onDragStart(tier: Tier, index: number, e: DragEvent): void {
  drag.tier = tier
  drag.from = index
  drag.over = index
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    // Firefox refuses to start a drag without payload.
    e.dataTransfer.setData('text/plain', String(index))
  }
}

function onDragOver(tier: Tier, index: number, e: DragEvent): void {
  if (drag.tier !== tier) return
  e.preventDefault()
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
  drag.over = index
}

function onDrop(tier: Tier, index: number, e: DragEvent): void {
  e.preventDefault()
  const from = drag.from
  const sameTier = drag.tier === tier
  onDragEnd()
  if (!sameTier || from < 0 || from === index) return
  move(tier, from, index)
}

function onDragEnd(): void {
  drag.tier = ''
  drag.from = -1
  drag.over = -1
}

/** Which edge of the row shows the insertion line (empty: no indicator). */
function dropLine(tier: Tier, index: number): 'top' | 'bottom' | '' {
  if (drag.tier !== tier || drag.from < 0 || drag.from === index || drag.over !== index) return ''
  return drag.from < drag.over ? 'bottom' : 'top'
}
</script>
