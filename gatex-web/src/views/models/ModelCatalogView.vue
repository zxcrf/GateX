<template>
  <Page>
    <!-- The upstream switch is off: nothing to list, and who can change that (系统设置). -->
    <section v-if="disabled" class="rounded-lg border border-border bg-surface" data-test="catalog-disabled">
      <GxEmptyState :title="t('models.disabledTitle')" :description="session.isPlatformAdmin ? t('models.disabledAdmin') : t('models.disabledMember')">
        <template v-if="session.isPlatformAdmin" #action>
          <RouterLink to="/platform/settings" class="gx-btn gx-btn-md gx-btn-default" data-test="catalog-settings-link">
            {{ t('models.openSettings') }}
          </RouterLink>
        </template>
      </GxEmptyState>
    </section>

    <section v-else-if="plaza.error.value" class="rounded-lg border border-border bg-surface" data-test="catalog-error">
      <TableEmpty :error="plaza.error.value" @retry="plaza.reload" />
    </section>

    <template v-else>
      <!-- 标准 still lists every model when the alias list could not be read (an alias then shows as a model of its own). -->
      <GxAlert v-if="aliasError && kind === 'standard'" type="warning" data-test="catalog-alias-error">
        {{ t('models.aliasLoadFailed') }}
        <template #action><GxButton size="sm" @click="plaza.reload">{{ t('house.list.retry') }}</GxButton></template>
      </GxAlert>
      <div class="flex flex-wrap items-center gap-3">
        <GxSearchInput v-model="keyword" class="w-full sm:w-72" :placeholder="t('models.search')" data-test="catalog-search" />
        <GxSelect id="catalog-kind" v-model="kind" class="w-full sm:w-28" :options="kindOptions" :searchable="false" :aria-label="t('models.kind.label')" data-test="catalog-kind" />
        <span v-if="plaza.data.value && !aliasesFailed" class="text-body text-fg-muted tabular-nums" data-test="catalog-count">{{ kind === 'alias' ? t('models.aliasCount', { models: shownModels }) : t('models.count', { models: shownModels, groups: shown.length }) }}</span>
      </div>

      <section v-if="plaza.data.value?.description" class="rounded-lg border border-border bg-surface p-4" data-test="catalog-note">
        <MarkdownLite :source="plaza.data.value.description" />
      </section>

      <div v-if="plaza.loading.value && !plaza.data.value" class="space-y-4" data-test="catalog-loading">
        <GxSkeleton v-for="i in 2" :key="i" height="160px" />
      </div>
      <section v-else-if="aliasesFailed" class="rounded-lg border border-border bg-surface" data-test="catalog-alias-load-error">
        <TableEmpty :error="t('models.aliasLoadFailedDetail', { message: aliasError })" @retry="plaza.reload" />
      </section>
      <section v-else-if="groups.length === 0" class="rounded-lg border border-border bg-surface" data-test="catalog-empty">
        <GxEmptyState :title="t('models.emptyTitle')" :description="session.isPlatformAdmin ? t('models.emptyAdmin') : t('models.emptyMember')" />
      </section>
      <section v-else-if="shown.length === 0 && keyword.trim()" class="rounded-lg border border-border bg-surface" data-test="catalog-no-match">
        <GxEmptyState :title="t('house.list.noResults')" :description="t('models.noMatch', { q: keyword.trim() })" />
      </section>
      <section v-else-if="shown.length === 0" class="rounded-lg border border-border bg-surface" data-test="catalog-alias-empty">
        <GxEmptyState :title="t('models.aliasEmpty')" />
      </section>

      <section v-for="g in aliasesFailed ? [] : shown" :key="g.id" class="overflow-hidden rounded-lg border border-border bg-surface" :data-test="`catalog-group-${g.id}`">
        <header class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-4 py-3">
          <h2 class="gx-card-title">{{ titleOf(g) }}</h2>
          <GxTag tone="neutral">{{ g.platform }}</GxTag>
          <GxTag v-if="g.subscription_type === 'subscription'" tone="brand">{{ t('usage.billing.subscription') }}</GxTag>
          <GxTag v-else-if="folded && isPublic(g)" tone="brand" :title="t('models.subscriptionTooHint')" data-test="group-subscription-too">{{ t('models.subscriptionToo') }}</GxTag>
          <span class="text-body text-fg-muted tabular-nums" data-test="group-rate">{{ t('models.rate', { rate: rateOf(g) }) }}</span>
          <span v-if="g.peak_rate_enabled" class="text-body text-fg-muted tabular-nums" data-test="group-peak">{{ t('models.peak', { start: g.peak_start, end: g.peak_end, rate: g.peak_rate_multiplier }) }}</span>
          <p v-if="g.description && !isCatalogOwnedNote(g.description)" class="w-full text-body text-fg-muted" data-test="group-desc">{{ g.description }}</p>
        </header>
        <GxDataTable :columns="columns" :data="g.rows" row-key="name">
          <template #cell-name="{ row }">
            <p class="font-medium text-fg">{{ row.name }}</p>
            <p v-if="row.target" class="text-caption text-fg-muted" data-test="alias-target">{{ t('models.aliasOf', { model: row.target }) }}</p>
            <p v-if="row.aliases.length" class="flex flex-wrap items-center gap-1 py-0.5" data-test="model-aliases">
              <span class="text-caption text-fg-muted">{{ t('models.aliases') }}</span>
              <GxTag v-for="a in row.aliases" :key="a">{{ a }}</GxTag>
            </p>
            <p v-for="n in row.notes" :key="n" class="text-caption text-fg-muted" data-test="model-note">{{ n }}</p>
          </template>
          <template #cell-input="{ row }"><span class="tabular-nums">{{ row.input }}</span></template>
          <template #cell-output="{ row }"><span class="tabular-nums">{{ row.output }}</span></template>
          <template #cell-cacheWrite="{ row }"><span class="tabular-nums">{{ row.cacheWrite }}</span></template>
          <template #cell-cacheRead="{ row }"><span class="tabular-nums">{{ row.cacheRead }}</span></template>
          <template #cell-official="{ row }"><span class="tabular-nums text-fg-muted">{{ row.official }}</span></template>
        </GxDataTable>
      </section>
    </template>
  </Page>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { getModelPlaza, getOwnModelAliases, type OwnModelAliases, type PlazaGroup, type PlazaModel } from '@/api/modelPlaza'
import { GxAlert, GxButton, GxDataTable, GxEmptyState, GxSearchInput, GxSelect, GxSkeleton, GxTag, type Column } from '@/components/base'
import { MarkdownLite, Page, TableEmpty } from '@/components/house'
import { useAsyncResource } from '@/composables/useAsyncResource'
import { useFeaturesStore } from '@/stores/features'
import { useSessionStore } from '@/stores/session'
import { isCatalogGroup, isPlanGroupName, PUBLIC_GROUP_NAME } from '@/utils/groupLabel'
import { billingMode, effectiveRate, officialPerMillion, paidPerMillion, requestPrices, requestRate, tierLabel, tokenIntervals, usesIndependentMediaRate } from './plazaPricing'

/**
 * A group description that carries the catalog publish's ownership marker is an internal note of the
 * administrators, not text for members. The same two checks as madeByGateX in
 * backend/internal/gatex/catalog/publish.go (PublicMarker and legacyPublicMarker).
 */
const isCatalogOwnedNote = (description: string) => description.includes('[gatex:public-gateway]') || description.includes('由 GateX 发布对账维护')

/**
 * 模型目录 (every role, read only): the groups the caller may use, with their models and what a call costs.
 * It is upstream's model plaza: which groups a member sees is the server's decision (the groups granted to
 * the team). Prices are per million tokens and already carry the group's rate (the user's own rate when the
 * administrator set one); the provider's list price is next to them. The page only reads: prices and
 * groups are not edited in GateX.
 *
 * Aliases (兼容名称, GateX's catalog mappings): an old name that calls a standard model on the public group,
 * at its price. Upstream's plaza lists an alias as a model of its own; GET /gatex/team/me/model-aliases says
 * which names those are (only the ones the caller may call). 标准 lists the standard models with their
 * aliases under each, case-only aliases included (the plaza never lists those); 兼容 lists the aliases, each
 * with the model it calls and that model's price.
 */
const { t } = useI18n()
const session = useSessionStore()
const features = useFeaturesStore()

type Kind = 'standard' | 'alias'
const kind = ref<Kind>('standard')
const kindOptions = computed(() => (['standard', 'alias'] as const).map((k) => ({ value: k, label: t(`models.kind.${k}`) })))

/** No alias known: every model is listed as it comes (also when the alias list could not be read). */
const NO_ALIASES: OwnModelAliases = { group_id: null, subscription_group_id: null, subscription_group_ids: [], items: [] }

const notEnabled = ref(false)
const plaza = useAsyncResource(async (signal) => {
  // The public settings first: while they say the plaza is off the endpoint is not asked at all
  // (it would only answer 404). When they could not be read, the endpoint's own answer decides.
  await features.ensure()
  if (features.loaded && features.flags.model_plaza_enabled === false) return null
  // The alias list failing does not fail the page: 标准 says so above the models, 兼容 shows the error.
  let aliasError: string | null = null
  const ownAliases = getOwnModelAliases(signal).catch((e: unknown) => {
    aliasError = errorMessage(e, String(e))
    return NO_ALIASES
  })
  try {
    const [data, aliases] = await Promise.all([getModelPlaza(signal), ownAliases])
    return { ...data, aliases, aliasError: aliasError as string | null }
  } catch (e) {
    // The endpoint's own answer while the switch is off (also when the public settings could not be read).
    if ((e as { status?: number } | null)?.status === 404) {
      notEnabled.value = true
      return null
    }
    throw e
  }
})
/** Off by the public setting `model_plaza_enabled`, or by the endpoint's 404. */
const disabled = computed(() => notEnabled.value || (features.loaded && features.flags.model_plaza_enabled === false))

const allGroups = computed(() => plaza.data.value?.groups ?? [])
/** The plans' groups by the ids the alias list gives. */
const planGroupIds = computed(() => aliasList.value.subscription_group_ids ?? [])
/** The catalog's groups: by the ids the alias list gives, else (that list not read) by their names. */
const isPublicGroup = (g: PlazaGroup) => (aliasList.value.group_id !== null ? g.id === aliasList.value.group_id : g.name === PUBLIC_GROUP_NAME)
const isSubscriptionGroup = (g: PlazaGroup) => (planGroupIds.value.length ? planGroupIds.value.includes(g.id) : isPlanGroupName(g.name))
/**
 * A plan's group lists the public group's models at the same prices (only the billing differs), so with both in
 * the plaza the plans' groups are folded into the public group, which says so.
 */
const folded = computed(() => allGroups.value.some(isPublicGroup) && allGroups.value.some(isSubscriptionGroup))
const groups = computed(() => (folded.value ? allGroups.value.filter((g) => !isSubscriptionGroup(g)) : allGroups.value))
/** The catalog's groups (by name) are 模型目录; any other by its own name. */
const titleOf = (g: PlazaGroup) => (isCatalogGroup(g.name) ? t('groupLabel.catalog') : g.name)
const keyword = ref('')
/** Why the alias list could not be read (null: it was, or the page is not loaded). */
const aliasError = computed(() => plaza.data.value?.aliasError ?? null)
/** 兼容 without an alias list: the error with a retry, not an empty list. */
const aliasesFailed = computed(() => kind.value === 'alias' && !!aliasError.value)

const rateOf = effectiveRate

const byName = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0)
const aliasList = computed(() => plaza.data.value?.aliases ?? NO_ALIASES)
/** Alias -> the code it calls. */
const aliasTarget = computed(() => new Map(aliasList.value.items.map((a) => [a.alias, a.model])))
/** Code -> its aliases, by name. */
const aliasesOf = computed(() => {
  const out = new Map<string, string[]>()
  for (const a of aliasList.value.items) out.set(a.model, [...(out.get(a.model) ?? []), a.alias])
  for (const names of out.values()) names.sort(byName)
  return out
})
/** Aliases exist on the catalog's groups only (the public group, and a plan's group shown alone). */
const isPublic = (g: PlazaGroup) => (aliasList.value.group_id !== null && g.id === aliasList.value.group_id) || planGroupIds.value.includes(g.id)

/**
 * One table row. The arithmetic is plazaPricing.ts (upstream's rule): a token model's four prices are per
 * million tokens at the group's effective rate; a model billed per request / image / video has no token
 * price, its price per unit is a note under the name, at its own rate (the group's independent image or
 * video rate when that is on, said in the note since it differs from the rate in the group header).
 * An alias row is its model's row under the alias's name, with `target` the model's code.
 */
function rowOf(m: PlazaModel, g: PlazaGroup, alias = '') {
  const p = m.pricing
  const mode = billingMode(m)
  const token = mode === 'token'
  const notes: string[] = []
  if (!token) {
    const unit = mode === 'image' ? 'Image' : 'Request'
    const prices = requestPrices(m, g)
    if (prices.length === 0) notes.push(t(`models.per${unit}`, { price: '-' }))
    for (const x of prices) notes.push(x.tier ? t(`models.per${unit}Tier`, x) : t(`models.per${unit}`, x))
    if (usesIndependentMediaRate(m, g)) notes.push(t(mode === 'image' ? 'models.imageRate' : 'models.videoRate', { rate: requestRate(m, g) }))
  } else {
    const tiers = tokenIntervals(m)
    if (tiers.length > 1) for (const iv of tiers) notes.push(t('models.tokenTier', { tier: tierLabel(iv), input: paidPerMillion(iv.input_price, g), output: paidPerMillion(iv.output_price, g) }))
  }
  for (const period of m.time_pricing?.periods ?? []) {
    notes.push(t(m.time_pricing?.weekdays_only ? 'models.timeWeekdays' : 'models.time', { start: period.start_time, end: period.end_time, rate: period.multiplier, tz: m.time_pricing!.timezone }))
  }
  const o = m.official_pricing
  const paid = (price: number | null | undefined): string => (token ? paidPerMillion(price, g) : '-')
  return {
    name: alias || m.name,
    target: alias ? m.name : '',
    aliases: !alias && isPublic(g) ? (aliasesOf.value.get(m.name) ?? []) : [],
    notes,
    input: paid(p?.input_price),
    output: paid(p?.output_price),
    cacheWrite: paid(p?.cache_write_price),
    cacheRead: paid(p?.cache_read_price),
    official: o && (o.input_price !== null || o.output_price !== null) ? `${officialPerMillion(o.input_price)} / ${officialPerMillion(o.output_price)}` : '-'
  }
}

const holds = (q: string, names: string[]) => !q || names.some((n) => n.toLowerCase().includes(q))

/** 标准: the models that are no alias, each with its aliases; the keyword matches the model or an alias. */
function standardRows(g: PlazaGroup, q: string) {
  const pub = isPublic(g)
  return (g.models ?? [])
    .filter((m) => !(pub && aliasTarget.value.has(m.name)))
    .map((m) => rowOf(m, g))
    .filter((r) => holds(q, [r.name, ...r.aliases]))
}

/** 兼容: the public group's aliases whose model the group lists; the keyword matches the alias or its model. */
function aliasRows(g: PlazaGroup, q: string) {
  if (!isPublic(g)) return []
  const models = new Map((g.models ?? []).map((m) => [m.name, m]))
  return [...aliasList.value.items]
    .sort((a, b) => byName(a.alias, b.alias))
    .flatMap((a) => {
      const m = models.get(a.model)
      return m && holds(q, [a.alias, a.model]) ? [rowOf(m, g, a.alias)] : []
    })
}

/** Groups with their rows of the chosen type; a group without a row is not shown while searching or in 兼容. */
const shown = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  const alias = kind.value === 'alias'
  return groups.value
    .map((g) => ({ ...g, rows: alias ? aliasRows(g, q) : standardRows(g, q) }))
    .filter((g) => (q || alias ? g.rows.length > 0 : true))
})
const shownModels = computed(() => shown.value.reduce((n, g) => n + g.rows.length, 0))

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('models.col.model') },
  { key: 'input', label: t('models.col.input'), class: 'text-right' },
  { key: 'output', label: t('models.col.output'), class: 'text-right' },
  { key: 'cacheWrite', label: t('models.col.cacheWrite'), class: 'text-right' },
  { key: 'cacheRead', label: t('models.col.cacheRead'), class: 'text-right' },
  { key: 'official', label: t('models.col.official'), class: 'text-right' }
])
</script>
