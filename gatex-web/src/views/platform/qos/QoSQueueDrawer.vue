<template>
  <GxDrawer
    :show="show"
    :title="editing ? t('qos.drawer.editTitle', { name: editing.name }) : t('qos.drawer.createTitle')"
    :width="720"
    :close-on-click-outside="false"
    canvas
    @close="requestClose"
  >
    <div class="flex min-h-0 flex-col gap-4">
      <form id="qos-queue-form" class="space-y-4" novalidate autocomplete="off" @submit.prevent="submit(false)">
        <!-- Default queue edit notice -->
        <GxAlert v-if="editing?.is_default" type="info" data-test="qos-default-edit-banner">
          {{ t('qos.drawer.defaultEditBanner') }}
        </GxAlert>

        <!-- Adaptive scenario preset cards (create mode only) -->
        <section v-if="!editing && templates.length > 0" class="space-y-2.5" data-test="qos-preset-section">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-body font-medium text-fg">{{ t('qos.drawer.presetSectionTitle') }}</span>
            <div class="flex items-center gap-2">
              <span class="text-caption text-fg-muted" data-test="qos-preset-current">
                {{ activeTemplateName ? t('qos.drawer.presetCurrentNamed', { name: activeTemplateName }) : t('qos.drawer.presetCurrentCustom') }}
              </span>
              <GxButton v-if="form.template_id !== null" size="sm" variant="text" data-test="qos-preset-reset" @click="resetToDefaults">
                {{ t('qos.drawer.resetDefaults') }}
              </GxButton>
            </div>
          </div>

          <div :class="['grid gap-2.5', presetGridClass]" data-test="qos-preset-grid">
            <button
              v-for="tpl in visibleTemplates"
              :key="tpl.id"
              type="button"
              :class="[
                'rounded-lg border p-3 text-left transition-colors',
                form.template_id === tpl.id
                  ? 'border-brand-600 bg-brand-50/60 ring-1 ring-brand-500/30'
                  : 'border-border bg-surface hover:border-brand-400 hover:bg-surface-2/60'
              ]"
              :data-test="`qos-preset-${tpl.code}`"
              @click="applyTemplate(tpl)"
            >
              <div class="flex min-w-0 items-center gap-1.5">
                <GxTag tone="brand" class="shrink-0">{{ t('qos.priorityLabel', { n: tpl.default_priority }) }}</GxTag>
                <span class="truncate text-body font-semibold text-fg">{{ tpl.name }}</span>
              </div>
              <p class="mt-1.5 text-caption font-medium tabular-nums text-brand-600">{{ presetMeta(tpl) }}</p>
              <p v-if="tpl.description" class="mt-1 truncate text-caption text-tertiary" :title="tpl.description">{{ tpl.description }}</p>
            </button>
          </div>

          <div v-if="overflowTemplates.length > 0" class="flex justify-end">
            <GxDropdown align="right" :min-width="260">
              <template #trigger="{ open, triggerAttrs }">
                <GxButton size="sm" data-test="qos-preset-more" v-bind="triggerAttrs">
                  {{ t('qos.drawer.morePresets', { n: overflowTemplates.length }) }}
                  <GxIcon name="chevronDown" size="14px" :class="['ml-1 transition-transform', open && 'rotate-180']" />
                </GxButton>
              </template>
              <div class="max-h-64 overflow-y-auto">
                <GxDropdownItem
                  v-for="tpl in overflowTemplates"
                  :key="tpl.id"
                  :data-test="`qos-preset-${tpl.code}`"
                  @click="applyTemplate(tpl)"
                >
                  {{ tpl.name }}
                  <template #hint>{{ presetMeta(tpl) }}</template>
                </GxDropdownItem>
              </div>
            </GxDropdown>
          </div>

          <GxAlert v-if="presetClampInfo" type="warning" data-test="qos-preset-clamp-warn">
            {{ t('qos.drawer.presetClampWarn', presetClampInfo) }}
          </GxAlert>
        </section>

        <!-- Core Card 1: Basic Info & Service Tier -->
        <DrawerSection :title="t('qos.drawer.basicSection')">
          <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
            <GxInput
              id="qos-name"
              v-model="form.name"
              :label="t('qos.drawer.name')"
              :placeholder="t('qos.drawer.namePlaceholder')"
              :error="msg('name')"
              required
              maxlength="100"
              data-test="qos-name"
            />
            <div>
              <div class="flex items-center pb-2">
                <label for="qos-code" class="gx-form-label !pb-0">
                  <span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('qos.drawer.code') }}
                </label>
                <GxTooltip :content="editing ? t('qos.drawer.queueCodeEditHint') : t('qos.drawer.queueCodeHint')" width-class="w-72">
                  <template #trigger>
                    <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                  </template>
                </GxTooltip>
              </div>
              <GxInput
                id="qos-code"
                v-model="form.code"
                :placeholder="t('qos.drawer.queueCodePlaceholder')"
                :error="msg('code')"
                required
                maxlength="64"
                data-test="qos-code"
              />
            </div>
            <div>
              <div class="flex items-center pb-2">
                <span class="gx-form-label !pb-0">{{ t('qos.drawer.priority') }}</span>
                <GxTooltip :content="t('qos.drawer.priorityHint')" width-class="w-64">
                  <template #trigger>
                    <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                  </template>
                </GxTooltip>
              </div>
              <div class="grid grid-cols-4 gap-1.5" role="group" :aria-label="t('qos.drawer.priority')" data-test="qos-priority">
                <button
                  v-for="p in QOS_PRIORITIES"
                  :key="p"
                  type="button"
                  :data-value="String(p)"
                  :aria-pressed="form.priority === p"
                  :class="[
                    'h-ctl rounded-md border text-body tabular-nums transition-colors',
                    form.priority === p
                      ? 'border-brand-600 bg-brand-50 font-semibold text-brand-700'
                      : 'border-border bg-surface text-fg-muted hover:border-brand-400 hover:text-fg'
                  ]"
                  @click="form.priority = p"
                >
                  {{ t('qos.priorityLabel', { n: p }) }}
                </button>
              </div>
              <p v-if="msg('priority')" class="gx-form-error">{{ msg('priority') }}</p>
            </div>
            <div>
              <div class="flex items-center pb-2">
                <span class="gx-form-label !pb-0">{{ t('qos.drawer.billingMultiplier') }}</span>
                <GxTooltip :content="t('qos.drawer.billingMultiplierHint')" width-class="w-72">
                  <template #trigger>
                    <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                  </template>
                </GxTooltip>
              </div>
              <div class="grid grid-cols-4 gap-1.5" role="group" :aria-label="t('qos.drawer.billingMultiplier')" data-test="qos-billing-multiplier">
                <button
                  v-for="opt in billingPresetOptions"
                  :key="opt.value"
                  type="button"
                  :data-value="opt.value"
                  :aria-pressed="!customBilling && Number(form.billing_multiplier) === Number(opt.value)"
                  :class="[
                    'h-ctl rounded-md border text-caption tabular-nums transition-colors',
                    !customBilling && Number(form.billing_multiplier) === Number(opt.value)
                      ? 'border-brand-600 bg-brand-50 font-semibold text-brand-700'
                      : 'border-border bg-surface text-fg-muted hover:border-brand-400 hover:text-fg'
                  ]"
                  @click="selectBillingPreset(opt.value)"
                >
                  {{ opt.label }}
                </button>
                <button
                  type="button"
                  data-value="custom"
                  :aria-pressed="customBilling"
                  :class="[
                    'h-ctl rounded-md border text-caption transition-colors',
                    customBilling
                      ? 'border-brand-600 bg-brand-50 font-semibold text-brand-700'
                      : 'border-border bg-surface text-fg-muted hover:border-brand-400 hover:text-fg'
                  ]"
                  @click="selectBillingCustom"
                >
                  {{ t('qos.drawer.billingCustomLabel') }}
                </button>
              </div>
              <GxInput
                v-if="customBilling"
                id="qos-billing-custom"
                v-model="form.billing_multiplier"
                class="mt-2"
                inputmode="decimal"
                :placeholder="t('qos.drawer.billingCustomPlaceholder')"
                :hint="t('qos.drawer.billingCustomHint')"
                :error="msg('billing_multiplier')"
                data-test="qos-billing-custom"
              >
                <template #suffix>
                  <span class="text-caption font-medium text-fg-muted">x</span>
                </template>
              </GxInput>
              <p v-else-if="msg('billing_multiplier')" class="gx-form-error">{{ msg('billing_multiplier') }}</p>
            </div>
          </div>
        </DrawerSection>

        <!-- Core Card 2: Concurrency Quota Allocation -->
        <DrawerSection :title="t('qos.drawer.quotaSection')">
          <template #extra>
            <span v-if="!editing?.is_default" class="text-caption tabular-nums text-fg-muted">
              {{ t('qos.drawer.quotaRemainingBadge', { n: remainingMinPct }) }}
            </span>
          </template>
          <div class="space-y-4">
            <div class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2">
              <GxInput
                id="qos-min-pct"
                v-model="form.min_pct"
                :label="t('qos.drawer.minPct')"
                :hint="minHint"
                :error="msg('min_pct')"
                :disabled="Boolean(editing?.is_default)"
                inputmode="numeric"
                data-test="qos-min-pct"
              />
              <div>
                <div class="flex items-center pb-2">
                  <label for="qos-max-pct" class="gx-form-label !pb-0">{{ t('qos.drawer.maxPct') }}</label>
                  <GxTooltip :content="t('qos.drawer.maxPctHint')" width-class="w-64">
                    <template #trigger>
                      <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                    </template>
                  </GxTooltip>
                </div>
                <GxInput
                  id="qos-max-pct"
                  v-model="form.max_pct"
                  :error="msg('max_pct')"
                  inputmode="numeric"
                  data-test="qos-max-pct"
                />
              </div>
            </div>

            <div class="rounded-md border border-border bg-surface-2/50 p-3 space-y-2" data-test="qos-drawer-balance">
              <div class="flex flex-wrap items-center justify-between gap-2 text-caption text-fg-muted">
                <span>{{ t('qos.balance.title') }}</span>
                <span class="tabular-nums">{{ t('qos.balance.allocated', { n: previewAllocatedPct, def: previewDefaultPct, defaultName: defaultQueueName }) }}</span>
              </div>
              <div class="flex h-2.5 w-full overflow-hidden rounded-full bg-surface-2">
                <div
                  v-for="seg in balanceSegments"
                  :key="seg.key"
                  :class="seg.color"
                  :style="{ width: `${seg.pct}%` }"
                  :title="`${seg.label}: ${seg.pct}%`"
                />
              </div>
            </div>

            <div class="flex items-start justify-between gap-4 rounded-md border border-border p-3">
              <div>
                <p class="text-body font-medium text-fg">{{ t('qos.drawer.hardReserve') }}</p>
                <p class="mt-0.5 text-caption text-fg-muted">{{ t('qos.drawer.hardReserveHint') }}</p>
              </div>
              <GxToggle v-model="form.hard_reserve" :aria-label="t('qos.drawer.hardReserve')" data-test="qos-hard-reserve" />
            </div>
          </div>
        </DrawerSection>

        <!-- Core Card 3: Full-Capacity Handling -->
        <DrawerSection :title="t('qos.drawer.queueOverflowSection')" data-test="qos-queue-overflow-section">
          <div class="space-y-4">
            <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-3" role="radiogroup" :aria-label="t('qos.drawer.overflowMode')">
              <button
                v-for="opt in overflowCardOptions"
                :key="opt.value"
                type="button"
                role="radio"
                :aria-checked="form.overflow_mode === opt.value"
                :class="[
                  'rounded-lg border p-3 text-left transition-colors',
                  form.overflow_mode === opt.value
                    ? 'border-brand-600 bg-brand-50/60 ring-1 ring-brand-500/30'
                    : 'border-border bg-surface hover:border-brand-400'
                ]"
                :data-test="`qos-overflow-${opt.value}`"
                @click="form.overflow_mode = opt.value"
              >
                <div class="flex items-center gap-2 font-medium text-fg">
                  <span
                    :class="[
                      'inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-full border',
                      form.overflow_mode === opt.value ? 'border-brand-600' : 'border-ink-300'
                    ]"
                  >
                    <span v-if="form.overflow_mode === opt.value" class="h-1.5 w-1.5 rounded-full bg-brand-600" />
                  </span>
                  <span class="text-body">{{ opt.title }}</span>
                </div>
                <p class="mt-1.5 text-caption leading-snug text-fg-muted">{{ opt.desc }}</p>
              </button>
            </div>

            <GxAlert v-if="form.overflow_mode === 'fail_fast'" type="info" data-test="qos-failfast-note">
              {{ t('qos.drawer.failFastNote') }}
            </GxAlert>

            <div v-else class="space-y-3">
              <div>
                <div class="flex items-center pb-2">
                  <label for="qos-wait" class="gx-form-label !pb-0">{{ t('qos.drawer.maxWaitSeconds') }}</label>
                  <GxTooltip :content="t('qos.drawer.maxWaitHint')" width-class="w-72">
                    <template #trigger>
                      <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                    </template>
                  </GxTooltip>
                </div>
                <GxInput
                  id="qos-wait"
                  v-model="form.max_wait_seconds"
                  :error="msg('max_wait_seconds')"
                  inputmode="numeric"
                  data-test="qos-wait"
                />
              </div>
              <GxAlert v-if="waitOver45" type="warning" data-test="qos-wait-over45-warning">
                {{ t('qos.drawer.waitOver45Warning') }}
              </GxAlert>
              <p v-if="form.overflow_mode === 'fallback'" class="text-caption text-fg-muted" data-test="qos-overflow-fallback-guide">
                {{ t('qos.drawer.overflowFallbackGuide') }}
                <RouterLink to="/platform/models" class="gx-link">{{ t('qos.drawer.overflowCatalogLink') }} →</RouterLink>
              </p>
            </div>
          </div>
        </DrawerSection>

        <!-- Collapsible Advanced Settings -->
        <section class="overflow-hidden rounded-lg border border-border bg-surface" data-test="qos-advanced-section">
          <button
            type="button"
            class="flex w-full items-center justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-surface-2/50"
            :aria-expanded="advancedOpen"
            data-test="qos-advanced-toggle"
            @click="advancedOpen = !advancedOpen"
          >
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-body font-medium text-fg">{{ t('qos.drawer.advancedSection') }}</span>
              <GxTag :tone="advancedCustomCount > 0 ? 'brand' : 'neutral'" data-test="qos-advanced-count">
                {{ t('qos.drawer.advancedCustomizedCount', { n: advancedCustomCount }) }}
              </GxTag>
            </div>
            <div class="flex items-center gap-2 text-caption text-fg-muted">
              <span class="max-sm:hidden">{{ t('qos.drawer.advancedSummaryHints') }}</span>
              <GxIcon name="chevronDown" size="14px" :class="['transition-transform', advancedOpen && 'rotate-180']" />
            </div>
          </button>

          <div v-show="advancedOpen" class="space-y-4 border-t border-border p-4">
            <!-- Wait depth (jump target from simulation strip) -->
            <div
              v-if="form.overflow_mode !== 'fail_fast'"
              ref="waitDepthRef"
              :class="['space-y-2 rounded-md border border-border p-3 transition-shadow', highlightWaitDepth && 'ring-2 ring-brand-500']"
              data-test="qos-wait-depth-block"
            >
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex items-center">
                  <span class="gx-form-label !pb-0">{{ t('qos.drawer.waitDepthMode') }}</span>
                  <GxTooltip :content="form.wait_depth_mode === 'fixed' ? t('qos.drawer.waitDepthHintFixed') : t('qos.drawer.waitDepthHintPct')" width-class="w-64">
                    <template #trigger>
                      <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                    </template>
                  </GxTooltip>
                </div>
                <div class="grid w-48 grid-cols-2 gap-1.5" role="group" :aria-label="t('qos.drawer.waitDepthMode')" data-test="qos-wait-depth-mode">
                  <button
                    v-for="opt in waitDepthModeOptions"
                    :key="opt.value"
                    type="button"
                    :data-value="opt.value"
                    :aria-pressed="form.wait_depth_mode === opt.value"
                    :class="[
                      'h-ctl rounded-md border px-2 text-caption transition-colors',
                      form.wait_depth_mode === opt.value
                        ? 'border-brand-600 bg-brand-50 font-semibold text-brand-700'
                        : 'border-border bg-surface text-fg-muted hover:border-brand-400 hover:text-fg'
                    ]"
                    @click="form.wait_depth_mode = opt.value"
                  >
                    {{ opt.label }}
                  </button>
                </div>
              </div>
              <GxInput
                id="qos-wait-depth-value"
                v-model="form.wait_depth_value"
                :label="form.wait_depth_mode === 'fixed' ? t('qos.drawer.waitDepthValueFixed') : t('qos.drawer.waitDepthValuePct')"
                :error="msg('wait_depth_value')"
                inputmode="numeric"
                data-test="qos-wait-depth-value"
              />
            </div>

            <!-- Per-Key & Per-User caps -->
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <div class="flex items-center pb-2">
                  <label for="qos-per-key" class="gx-form-label !pb-0">{{ t('qos.drawer.perKeyMax') }}</label>
                  <GxTooltip :content="t('qos.drawer.perKeyMaxHint')" width-class="w-64">
                    <template #trigger>
                      <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                    </template>
                  </GxTooltip>
                </div>
                <GxInput
                  id="qos-per-key"
                  v-model="form.per_key_max"
                  :error="msg('per_key_max')"
                  inputmode="numeric"
                  data-test="qos-per-key"
                />
              </div>
              <div>
                <div class="flex items-center pb-2">
                  <label for="qos-per-user" class="gx-form-label !pb-0">{{ t('qos.drawer.perUserMax') }}</label>
                  <GxTooltip :content="t('qos.drawer.perUserMaxHint')" width-class="w-64">
                    <template #trigger>
                      <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                    </template>
                  </GxTooltip>
                </div>
                <GxInput
                  id="qos-per-user"
                  v-model="form.per_user_max"
                  :error="msg('per_user_max')"
                  inputmode="numeric"
                  data-test="qos-per-user"
                />
              </div>
            </div>

            <!-- Routing policy + live capability preview -->
            <div class="space-y-2">
              <div class="flex flex-wrap items-baseline justify-between gap-2">
                <label for="qos-policy" class="gx-form-label !mb-0">{{ t('qos.drawer.routingPolicy') }}</label>
                <span class="text-caption text-fg-muted">{{ t('qos.drawer.routingPolicySub') }}</span>
              </div>
              <GxSelect id="qos-policy" v-model="form.routing_policy_id" :options="policyOptions" clearable data-test="qos-policy" />
              <div class="rounded-md border border-border bg-surface-2/60 p-3 space-y-2" data-test="qos-policy-summary">
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <span class="text-caption font-medium text-fg">{{ t('qos.drawer.policySummaryTitle') }}</span>
                  <RouterLink to="/platform/routing-policies" class="gx-link text-caption">{{ t('qos.drawer.policyViewLink') }}</RouterLink>
                </div>
                <div v-if="selectedPolicy" class="space-y-1.5">
                  <div class="flex flex-wrap gap-1.5">
                    <GxTag v-for="cap in selectedPolicyCaps" :key="cap.label" :tone="cap.tone">{{ cap.label }}</GxTag>
                  </div>
                  <p v-if="selectedPolicy.description" class="text-caption text-fg-muted">{{ selectedPolicy.description }}</p>
                </div>
                <p v-else class="text-caption text-fg-muted">{{ t('qos.drawer.policyEmptySummary') }}</p>
              </div>
            </div>

            <!-- Group tag & description -->
            <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <div class="flex items-center pb-2">
                  <label for="qos-group-tag" class="gx-form-label !pb-0">{{ t('qos.drawer.groupTag') }}</label>
                  <GxTooltip :content="t('qos.drawer.groupTagHint')" width-class="w-64">
                    <template #trigger>
                      <GxIcon name="question" size="14px" class="cursor-help text-tertiary transition-colors hover:text-brand-500" />
                    </template>
                  </GxTooltip>
                </div>
                <GxInput
                  id="qos-group-tag"
                  v-model="form.group_tag"
                  :placeholder="t('qos.drawer.groupTagPlaceholder')"
                  :error="msg('group_tag')"
                  maxlength="64"
                  data-test="qos-group-tag"
                />
              </div>
              <div class="sm:col-span-2">
                <GxTextArea
                  id="qos-desc"
                  v-model="form.description"
                  :label="t('qos.drawer.description')"
                  :placeholder="t('qos.drawer.descriptionPlaceholder')"
                  rows="2"
                  data-test="qos-desc"
                />
              </div>
            </div>

            <!-- Sub-collapsible capacity planning reference -->
            <div class="rounded-md border border-border bg-surface-2/40">
              <button
                type="button"
                class="flex w-full items-center justify-between px-3 py-2 text-left text-caption font-medium text-fg"
                :aria-expanded="planningOpen"
                data-test="qos-planning-toggle"
                @click="planningOpen = !planningOpen"
              >
                <span>{{ t('qos.drawer.planningRefTitle') }}</span>
                <GxIcon name="chevronDown" size="14px" :class="['transition-transform', planningOpen && 'rotate-180']" />
              </button>
              <div v-show="planningOpen" class="space-y-3 border-t border-border p-3">
                <p class="text-caption text-fg-muted">{{ t('qos.drawer.planningRefHint') }}</p>
                <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <GxInput id="qos-isl" v-model="form.profile_isl" :label="t('qos.drawer.profileISL')" :error="msg('profile_isl')" inputmode="numeric" data-test="qos-isl" />
                  <GxInput id="qos-osl" v-model="form.profile_osl" :label="t('qos.drawer.profileOSL')" :error="msg('profile_osl')" inputmode="numeric" data-test="qos-osl" />
                  <GxInput id="qos-cache" v-model="form.profile_cache_hit_pct" :label="t('qos.drawer.profileCacheHit')" :error="msg('profile_cache_hit_pct')" inputmode="numeric" data-test="qos-cache" />
                </div>
                <GxAlert v-if="highCacheHit" type="warning" data-test="qos-cache-warning">{{ t('qos.drawer.profileCacheWarning') }}</GxAlert>
                <GxAlert v-if="longInputHighBorrow" type="warning" data-test="qos-long-input-warning">{{ t('qos.drawer.profileLongInputWarning') }}</GxAlert>
              </div>
            </div>
          </div>
        </section>
      </form>
    </div>

    <template #footer>
      <div class="w-full space-y-2.5">
        <!-- Live Effect Simulation Strip (pinned cleanly inside drawer footer) -->
        <div
          :class="[
            'rounded-lg border px-3.5 py-2.5',
            simInverted ? 'border-danger-300 bg-danger-50' : 'border-brand-200 bg-brand-50/50'
          ]"
          data-test="qos-sim-strip"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2">
              <span :class="['text-caption font-semibold', simInverted ? 'text-danger-700' : 'text-brand-700']">
                {{ t('qos.drawer.simTitle') }}
              </span>
              <div class="w-64 max-w-full">
                <GxSelect
                  id="qos-sim-model"
                  v-model="simModelKey"
                  :options="simSelectOptions"
                  :searchable="false"
                  aria-label="Sample model"
                  data-test="qos-sim-model"
                />
              </div>
            </div>
            <button
              v-if="form.overflow_mode !== 'fail_fast' && !simInverted"
              type="button"
              class="gx-link text-caption"
              data-test="qos-sim-jump-wait-depth"
              @click="jumpToWaitDepth"
            >
              {{ t('qos.drawer.simAdjustWaitDepth') }}
            </button>
          </div>
          <p v-if="simInverted" class="mt-1.5 text-caption font-medium text-danger-700" data-test="qos-sim-error">
            {{ t('qos.drawer.simErrorInverted', { max: simMaxPct, min: simMinPct }) }}
          </p>
          <template v-else>
            <p class="mt-1.5 text-caption leading-relaxed text-fg" data-test="qos-sim-text">
              <template v-if="simSummary.unlimited">
                当前样本模型不限并发上限，请求直通上游；按 <strong class="whitespace-nowrap font-semibold tabular-nums text-brand-700">{{ simSummary.billing }}</strong> 计费。
              </template>
              <template v-else>
                保底 <strong class="whitespace-nowrap font-semibold tabular-nums text-brand-700">{{ simSummary.min }} 个并发</strong>（{{ simSummary.reserve }}），闲时最多用到 <strong class="whitespace-nowrap font-semibold tabular-nums text-brand-700">{{ simSummary.max }} 个并发</strong>；<template v-if="simSummary.waitMode === 'fail_fast'">不排队，满额直接返回 429</template><template v-else-if="simSummary.waitMode === 'none'">不排队（深度 0），满额直接处理</template><template v-else>满载最多排 <strong class="whitespace-nowrap font-semibold tabular-nums text-brand-700">{{ simSummary.depth }} 个请求</strong> 等 <strong class="whitespace-nowrap font-semibold tabular-nums text-brand-700">{{ simSummary.sec }} 秒</strong>，{{ simSummary.overflow }}</template>；按 <strong class="whitespace-nowrap font-semibold tabular-nums text-brand-700">{{ simSummary.billing }}</strong> 计费。
              </template>
            </p>
            <p v-if="activeSimSample.overrideEnabled" class="mt-1 text-caption text-warning-700" data-test="qos-sim-override-notice">
              {{ t('qos.drawer.simOverrideNotice') }}
            </p>
          </template>
        </div>

        <div class="flex flex-wrap items-center justify-end gap-2">
          <span class="mr-auto text-caption text-fg-muted">{{ t('qos.drawer.hotReloadHint') }}</span>
          <GxButton @click="requestClose">{{ t('common.cancel') }}</GxButton>
          <GxButton :variant="editing ? 'primary' : 'default'" :loading="submitting && !saveAndBindIntent" data-test="qos-save" @click="submit(false)">
            {{ t('qos.drawer.save') }}
          </GxButton>
          <GxButton v-if="!editing" variant="primary" :loading="submitting && saveAndBindIntent" data-test="qos-save-and-bind" @click="submit(true)">
            {{ t('qos.drawer.saveAndBind') }}
          </GxButton>
        </div>
      </div>
    </template>

    <GxConfirmDialog
      :show="confirmDiscard"
      :title="t('house.form.unsavedTitle')"
      :message="t('house.form.unsavedMessage')"
      :confirm-text="t('house.form.discard')"
      :cancel-text="t('house.form.keepEditing')"
      danger
      @confirm="discard"
      @cancel="confirmDiscard = false"
    />
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import type { CatalogListItem } from '@/api/catalog'
import { errorKey, errorMessage } from '@/api/errors'
import {
  QOS_BILLING_MULTIPLIERS,
  QOS_DEFAULT_BILLING_MULTIPLIER,
  QOS_LIMITS,
  QOS_PRIORITIES,
  QOS_QUEUE_CODE_RE,
  allocateSlotsPreview,
  computeWaitDepthPreview,
  createQoSQueue,
  formatBillingMultiplier,
  isPresetBillingMultiplier,
  isQoSBillingMultiplier,
  normalizeQueueCode,
  updateQoSQueue,
  type QoSModelMetrics,
  type QoSOverflowMode,
  type QoSQueue,
  type QoSTemplate,
  type QoSWaitDepthMode
} from '@/api/qos'
import type { RoutingPolicy } from '@/api/routingPolicies'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxConfirmDialog, GxDrawer, GxDropdown, GxDropdownItem, GxInput, GxSelect, GxTag, GxTextArea, GxToggle, GxTooltip, useToast } from '@/components/base'
import { DrawerSection } from '@/components/house'
import { GxIcon } from '@/components/icons'

interface Props {
  show: boolean
  editing: QoSQueue | null
  queues: QoSQueue[]
  templates: QoSTemplate[]
  policies: RoutingPolicy[]
  models?: QoSModelMetrics[]
  catalogModels?: CatalogListItem[]
}

const props = withDefaults(defineProps<Props>(), {
  models: () => [],
  catalogModels: () => []
})
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'saved', q: QoSQueue): void
  (e: 'saved-and-bind', q: QoSQueue): void
}>()

const { t } = useI18n()
const toast = useToast()

const SEG_TONES = ['bg-brand-600', 'bg-success-500', 'bg-warning-500', 'bg-info-500'] as const

interface QueueForm {
  name: string
  code: string
  group_tag: string
  description: string
  template_id: number | null
  priority: number
  max_wait_seconds: string
  wait_depth_mode: QoSWaitDepthMode
  wait_depth_value: string
  overflow_mode: QoSOverflowMode
  routing_policy_id: number | null
  profile_isl: string
  profile_osl: string
  profile_cache_hit_pct: string
  min_pct: string
  max_pct: string
  hard_reserve: boolean
  per_key_max: string
  per_user_max: string
  billing_multiplier: string
}

const blankForm = (remainPct = 10): QueueForm => {
  const defMin = Math.min(10, Math.max(0, Math.floor(remainPct)))
  return {
    name: '',
    code: '',
    group_tag: '',
    description: '',
    template_id: null,
    priority: 2,
    max_wait_seconds: '10',
    wait_depth_mode: 'pct',
    wait_depth_value: '50',
    overflow_mode: 'retry_pool',
    routing_policy_id: null,
    profile_isl: '2000',
    profile_osl: '512',
    profile_cache_hit_pct: '0',
    min_pct: String(defMin),
    max_pct: String(Math.max(defMin, 60)),
    hard_reserve: false,
    per_key_max: '0',
    per_user_max: '0',
    billing_multiplier: String(QOS_DEFAULT_BILLING_MULTIPLIER)
  }
}

const formFrom = (q: QoSQueue): QueueForm => ({
  name: q.name,
  code: q.code,
  group_tag: q.group_tag ?? '',
  description: q.description ?? '',
  template_id: q.template_id,
  priority: q.priority,
  max_wait_seconds: String(q.max_wait_seconds),
  wait_depth_mode: q.wait_depth_mode === 'fixed' ? 'fixed' : 'pct',
  wait_depth_value: String(q.wait_depth_value ?? (q.wait_depth_mode === 'fixed' ? 0 : 50)),
  overflow_mode: q.overflow_mode,
  routing_policy_id: q.routing_policy_id,
  profile_isl: String(q.profile_isl),
  profile_osl: String(q.profile_osl),
  profile_cache_hit_pct: String(q.profile_cache_hit_pct),
  min_pct: String(q.min_pct),
  max_pct: String(q.max_pct),
  hard_reserve: q.hard_reserve,
  per_key_max: String(q.per_key_max),
  per_user_max: String(q.per_user_max ?? 0),
  billing_multiplier: String(isQoSBillingMultiplier(q.billing_multiplier) ? q.billing_multiplier : QOS_DEFAULT_BILLING_MULTIPLIER)
})

const form = reactive<QueueForm>(blankForm())
let initialForm = ''
const errors = ref<Record<string, string>>({})
const submitting = ref(false)
const saveAndBindIntent = ref(false)
const confirmDiscard = ref(false)
const advancedOpen = ref(false)
const planningOpen = ref(false)
const presetClampInfo = ref<{ remain: number; suggested: number; applied: number } | null>(null)
const waitDepthRef = ref<HTMLElement | null>(null)
const highlightWaitDepth = ref(false)
const simModelKey = ref('')
const customBilling = ref(false)

const billingPresetOptions = computed(() =>
  QOS_BILLING_MULTIPLIERS.map((m) => ({ value: String(m), label: formatBillingMultiplier(m) }))
)
const overflowCardOptions = computed<Array<{ value: QoSOverflowMode; title: string; desc: string }>>(() => [
  { value: 'retry_pool', title: t('qos.drawer.overflowOptions.retry_pool.title'), desc: t('qos.drawer.overflowOptions.retry_pool.desc') },
  { value: 'fallback', title: t('qos.drawer.overflowOptions.fallback.title'), desc: t('qos.drawer.overflowOptions.fallback.desc') },
  { value: 'fail_fast', title: t('qos.drawer.overflowOptions.fail_fast.title'), desc: t('qos.drawer.overflowOptions.fail_fast.desc') }
])
const waitDepthModeOptions = computed<Array<{ value: QoSWaitDepthMode; label: string }>>(() => [
  { value: 'pct', label: t('qos.drawer.waitDepthPct') },
  { value: 'fixed', label: t('qos.drawer.waitDepthFixed') }
])
const policyOptions = computed(() => [
  { value: null, label: t('qos.drawer.routingPolicyGlobalDefault') },
  ...props.policies.map((p) => ({ value: p.id, label: p.name }))
])

const visibleTemplates = computed(() => props.templates.slice(0, 6))
const overflowTemplates = computed(() => props.templates.slice(6))
const presetGridClass = computed(() => {
  const n = visibleTemplates.value.length
  if (n <= 2) return 'grid-cols-1 sm:grid-cols-2'
  if (n <= 4) return 'grid-cols-2 sm:grid-cols-4'
  return 'grid-cols-2 sm:grid-cols-3'
})
const activeTemplateName = computed(() => props.templates.find((tpl) => tpl.id === form.template_id)?.name ?? '')

function presetDefaultsByCode(code: string): { multiplier: string; hardReserve: boolean } {
  const c = code.trim().toLowerCase()
  if (c === 'realtime') return { multiplier: '1.5', hardReserve: true }
  if (c === 'batch') return { multiplier: '0.5', hardReserve: false }
  return { multiplier: '1', hardReserve: false }
}

function presetMeta(tpl: QoSTemplate): string {
  const rec = presetDefaultsByCode(tpl.code)
  const parts = [`${formatBillingMultiplier(Number(rec.multiplier))}`]
  parts.push(rec.hardReserve ? t('qos.hardReserveTag') : t('qos.softQuotaTag'))
  if (tpl.default_overflow_mode === 'fail_fast') parts.push(t('qos.drawer.overflowOptions.fail_fast.title'))
  else parts.push(`${tpl.default_max_wait_seconds}s`)
  return parts.join(' · ')
}

const selectedPolicy = computed(() =>
  form.routing_policy_id != null ? props.policies.find((p) => p.id === form.routing_policy_id) ?? null : null
)
const selectedPolicyCaps = computed<Array<{ label: string; tone: 'brand' | 'warning' | 'success' | 'neutral' }>>(() => {
  const p = selectedPolicy.value
  if (!p) return []
  const out: Array<{ label: string; tone: 'brand' | 'warning' | 'success' | 'neutral' }> = []
  const modeKey =
    p.selection_mode === 'ttft'
      ? 'qos.drawer.policyModeTtft'
      : p.selection_mode === 'tpot'
        ? 'qos.drawer.policyModeTpot'
        : p.selection_mode === 'weight'
          ? 'qos.drawer.policyModeWeight'
          : 'qos.drawer.policyModeDefault'
  out.push({ label: t(modeKey), tone: p.selection_mode === 'default' ? 'neutral' : 'brand' })
  if (p.sensitive_hard_filter_enabled) out.push({ label: t('qos.drawer.policyCapRegion'), tone: 'warning' })
  if (p.vip_fast_tier_enabled) out.push({ label: t('qos.drawer.policyCapVip'), tone: 'brand' })
  if (p.ttft_p99_fallback_enabled) out.push({ label: t('qos.drawer.policyCapSlow'), tone: 'success' })
  if (p.model_fallback_enabled) out.push({ label: t('qos.drawer.policyCapFallback'), tone: 'neutral' })
  return out
})

const advancedCustomCount = computed(() => {
  let n = 0
  if (form.overflow_mode !== 'fail_fast' && (form.wait_depth_mode !== 'pct' || form.wait_depth_value.trim() !== '50')) n++
  if (form.per_key_max.trim() !== '0' && form.per_key_max.trim() !== '') n++
  if (form.per_user_max.trim() !== '0' && form.per_user_max.trim() !== '') n++
  if (form.routing_policy_id != null) n++
  if (form.group_tag.trim() !== '') n++
  if (form.description.trim() !== '') n++
  return n
})

const highCacheHit = computed(() => {
  const s = form.profile_cache_hit_pct.trim()
  return /^\d+$/.test(s) && Number(s) >= 50
})

const longInputHighBorrow = computed(() => {
  const isl = form.profile_isl.trim()
  const mx = form.max_pct.trim()
  return /^\d+$/.test(isl) && /^\d+$/.test(mx) && Number(isl) >= 16384 && Number(mx) > 50
})

const waitOver45 = computed(() => {
  if (form.overflow_mode === 'fail_fast') return false
  const s = form.max_wait_seconds.trim()
  return /^\d+$/.test(s) && Number(s) > QOS_LIMITS.waitWarnSeconds
})

const otherEnabledNonDefaultSum = computed(() =>
  props.queues.filter((q) => q.enabled && !q.is_default && q.id !== props.editing?.id).reduce((s, q) => s + q.min_pct, 0)
)
const remainingMinPct = computed(() => Math.max(0, 100 - otherEnabledNonDefaultSum.value))

const currentMinNum = computed(() => {
  const n = Number(form.min_pct.trim())
  return Number.isFinite(n) && n >= 0 ? Math.min(100, Math.floor(n)) : 0
})
const previewAllocatedPct = computed(() => {
  if (props.editing?.is_default) return otherEnabledNonDefaultSum.value
  if (props.editing && !props.editing.enabled) return otherEnabledNonDefaultSum.value
  return otherEnabledNonDefaultSum.value + currentMinNum.value
})
const previewDefaultPct = computed(() => Math.max(0, 100 - previewAllocatedPct.value))
const defaultQueueName = computed(() => {
  if (props.editing?.is_default) return form.name.trim() || props.editing.name
  return props.queues.find((q) => q.is_default)?.name || t('qos.defaultTag')
})
const minHint = computed(() => {
  if (props.editing?.is_default) return t('qos.drawer.defaultMinLockedHint', { n: previewDefaultPct.value })
  return t('qos.drawer.minPctShortHint', { remain: remainingMinPct.value, afterDefault: previewDefaultPct.value })
})

const balanceSegments = computed(() => {
  const nonDef = props.queues.filter((q) => q.enabled && !q.is_default && q.id !== props.editing?.id).map((q) => ({ key: String(q.id), label: q.name, pct: q.min_pct }))
  if (!props.editing?.is_default && (!props.editing || props.editing.enabled)) {
    nonDef.push({ key: 'current', label: form.name.trim() || form.code.trim() || t('qos.createQueue'), pct: currentMinNum.value })
  }
  const segs: Array<{ key: string; label: string; pct: number; color: string }> = nonDef
    .filter((s) => s.pct > 0)
    .map((s, idx) => ({ ...s, color: SEG_TONES[idx % SEG_TONES.length] }))
  if (previewDefaultPct.value > 0) segs.push({ key: 'default', label: defaultQueueName.value, pct: previewDefaultPct.value, color: 'bg-ink-300' })
  return segs
})

/* ---- Live simulation strip ---- */
interface SimSample {
  key: string
  label: string
  cm: number
  passthrough: boolean
  overrideEnabled: boolean
}

const simSampleOptions = computed<SimSample[]>(() => {
  const out: SimSample[] = []
  const catByCode = new Map(props.catalogModels.map((m) => [m.code.toLowerCase(), m]))
  for (const m of props.models) {
    const cat = catByCode.get(m.model_code.toLowerCase())
    const cap = cat?.capped_cm ?? 0
    const overrideEnabled = Boolean(cat?.qos_override_enabled)
    const capSuffix = cap > 0 ? t('qos.drawer.simCapSuffix', { n: cap }) : ''
    const overrideSuffix = overrideEnabled ? t('qos.drawer.simOverrideSuffix') : ''
    const label = m.passthrough || m.effective_cm <= 0
      ? `${m.model_code} · ${t('qos.drawer.simSampleUnlimited')}${overrideSuffix}`
      : `${m.model_code} · ${m.effective_cm}${capSuffix}${overrideSuffix}`
    out.push({ key: `m:${m.model_code}`, label, cm: m.effective_cm, passthrough: m.passthrough, overrideEnabled })
  }
  if (out.length === 0) {
    out.push({ key: 'std:20', label: '标准样本 · 20', cm: 20, passthrough: false, overrideEnabled: false })
  }
  return out
})

const simSelectOptions = computed(() => simSampleOptions.value.map((s) => ({ value: s.key, label: s.label })))
const activeSimSample = computed<SimSample>(() => simSampleOptions.value.find((s) => s.key === simModelKey.value) ?? simSampleOptions.value[0])
const simMinPct = computed(() => (props.editing?.is_default ? previewDefaultPct.value : currentMinNum.value))
const simMaxPct = computed(() => {
  const n = Number(form.max_pct.trim())
  return Number.isFinite(n) && n >= 0 ? Math.min(100, Math.floor(n)) : 0
})
const simInverted = computed(() => simMaxPct.value < simMinPct.value)

interface SimSummary {
  unlimited: boolean
  min: number
  max: number
  reserve: string
  waitMode: 'fail_fast' | 'none' | 'queue'
  depth: number
  sec: number
  overflow: string
  billing: string
}

const simSummary = computed<SimSummary>(() => {
  const rawMult = Number(form.billing_multiplier.trim())
  const billingLabel = !isQoSBillingMultiplier(rawMult)
    ? t('qos.drawer.simBillingCustom', { mult: '—' })
    : Math.round(rawMult * 100) / 100 === 0.5
      ? t('qos.drawer.simBillingEconomy')
      : Math.round(rawMult * 100) / 100 === 1
        ? t('qos.drawer.simBillingStandard')
        : Math.round(rawMult * 100) / 100 === 1.5
          ? t('qos.drawer.simBillingPremium')
          : t('qos.drawer.simBillingCustom', { mult: formatBillingMultiplier(rawMult) })
  const sample = activeSimSample.value
  const reserve = form.hard_reserve ? t('qos.drawer.simReserveHard') : t('qos.drawer.simReserveSoft')
  const sec = Number(form.max_wait_seconds) || 10
  const overflow = form.overflow_mode === 'fallback' ? t('qos.drawer.simOverflowFallback') : t('qos.drawer.simOverflowRetry')
  if (sample.passthrough || sample.cm <= 0) {
    return { unlimited: true, min: 0, max: 0, reserve, waitMode: 'none', depth: 0, sec, overflow, billing: billingLabel }
  }
  const simID = props.editing?.id ?? -1
  const specs = props.queues
    .filter((q) => q.enabled && q.id !== props.editing?.id)
    .map((q) => ({
      queue_id: q.id,
      priority: q.priority,
      min_pct: q.is_default ? previewDefaultPct.value : q.min_pct,
      max_pct: q.is_default ? Math.max(q.max_pct, previewDefaultPct.value) : q.max_pct,
      is_default: q.is_default
    }))
  specs.push({
    queue_id: simID,
    priority: form.priority,
    min_pct: simMinPct.value,
    max_pct: Math.max(simMinPct.value, simMaxPct.value),
    is_default: Boolean(props.editing?.is_default)
  })
  const alloc = allocateSlotsPreview(sample.cm, specs).get(simID) ?? { min_slots: 0, max_slots: 0 }
  const depth = computeWaitDepthPreview(alloc.max_slots, form.wait_depth_mode, Number(form.wait_depth_value), form.overflow_mode)
  const waitMode: 'fail_fast' | 'none' | 'queue' =
    form.overflow_mode === 'fail_fast' ? 'fail_fast' : depth <= 0 ? 'none' : 'queue'
  return { unlimited: false, min: alloc.min_slots, max: alloc.max_slots, reserve, waitMode, depth, sec, overflow, billing: billingLabel }
})

function selectBillingPreset(val: string): void {
  customBilling.value = false
  form.billing_multiplier = val
}

async function selectBillingCustom(): Promise<void> {
  customBilling.value = true
  if (!form.billing_multiplier.trim() || isPresetBillingMultiplier(Number(form.billing_multiplier))) {
    form.billing_multiplier = '1.25'
  }
  await nextTick()
  document.getElementById('qos-billing-custom')?.focus()
}

async function jumpToWaitDepth(): Promise<void> {
  advancedOpen.value = true
  await nextTick()
  waitDepthRef.value?.scrollIntoView?.({ behavior: 'smooth', block: 'center' })
  highlightWaitDepth.value = true
  window.setTimeout(() => {
    highlightWaitDepth.value = false
  }, 1600)
}

const snapshot = () => JSON.stringify(form)
const isDirty = () => snapshot() !== initialForm

function reset(next: QueueForm): void {
  Object.assign(form, next)
  customBilling.value = !isPresetBillingMultiplier(Number(next.billing_multiplier))
  initialForm = snapshot()
  errors.value = {}
  confirmDiscard.value = false
  presetClampInfo.value = null
  planningOpen.value = false
  saveAndBindIntent.value = false
  advancedOpen.value = Boolean(props.editing && (props.editing.per_key_max > 0 || (props.editing.per_user_max ?? 0) > 0))
  simModelKey.value = simSampleOptions.value[0]?.key ?? 'std:20'
}

watch(
  [() => props.show, () => props.editing?.id] as const,
  ([open]) => {
    if (!open) return
    reset(props.editing ? formFrom(props.editing) : blankForm(remainingMinPct.value))
  },
  { immediate: true }
)

watch(
  () => snapshot(),
  () => {
    if (Object.keys(errors.value).length) errors.value = {}
  },
  { flush: 'sync' }
)

function resetToDefaults(): void {
  if (form.template_id === null) return
  const defaults = blankForm(remainingMinPct.value)
  Object.assign(form, {
    ...defaults,
    name: form.name,
    code: form.code
  })
  customBilling.value = false
  presetClampInfo.value = null
  toast.info(t('qos.drawer.resetDefaultsToast'))
}

function applyTemplate(tpl: QoSTemplate): void {
  const rec = presetDefaultsByCode(tpl.code)
  const appliedMin = Math.min(tpl.default_min_pct, remainingMinPct.value)
  form.template_id = tpl.id
  form.priority = tpl.default_priority
  form.max_wait_seconds = String(tpl.default_max_wait_seconds)
  form.wait_depth_mode = tpl.default_wait_depth_mode === 'fixed' ? 'fixed' : 'pct'
  form.wait_depth_value = String(tpl.default_wait_depth_value ?? (tpl.default_wait_depth_mode === 'fixed' ? 0 : 50))
  form.overflow_mode = tpl.default_overflow_mode
  form.routing_policy_id = tpl.default_routing_policy_id
  form.profile_isl = String(tpl.default_profile_isl)
  form.profile_osl = String(tpl.default_profile_osl)
  form.profile_cache_hit_pct = String(tpl.default_profile_cache_hit_pct)
  form.min_pct = String(appliedMin)
  form.max_pct = String(Math.max(tpl.default_max_pct, appliedMin))
  form.per_user_max = String(tpl.default_per_user_max ?? 0)
  form.billing_multiplier = rec.multiplier
  customBilling.value = false
  form.hard_reserve = rec.hardReserve

  if (tpl.default_min_pct > remainingMinPct.value) {
    presetClampInfo.value = { remain: remainingMinPct.value, suggested: tpl.default_min_pct, applied: appliedMin }
    toast.warning(t('qos.toast.presetClamped', { remain: remainingMinPct.value, applied: appliedMin }))
  } else {
    presetClampInfo.value = null
    toast.info(t('qos.drawer.presetAppliedToast', { name: tpl.name }))
  }
}

const msg = (field: string): string | undefined => {
  const k = errors.value[field]
  return k ? t(`qos.error.${k}`) : undefined
}

const isInt = (raw: string, min: number, max: number): boolean => {
  const s = raw.trim()
  if (!/^\d+$/.test(s)) return false
  const n = Number(s)
  return n >= min && n <= max
}

function validate(): Record<string, string> {
  const e: Record<string, string> = {}
  const name = form.name.trim()
  const code = normalizeQueueCode(form.code)
  if (!name) e.name = 'nameRequired'
  else if (name.length > QOS_LIMITS.nameMax) e.name = 'nameTooLong'
  if (!code) e.code = 'codeRequired'
  else if (!QOS_QUEUE_CODE_RE.test(code)) e.code = 'queueCodeInvalid'
  if (form.group_tag.trim().length > QOS_LIMITS.groupTagMax) e.group_tag = 'groupTagTooLong'
  if (!QOS_PRIORITIES.includes(form.priority as 1 | 2 | 3 | 4)) e.priority = 'priorityInvalid'
  if (form.overflow_mode !== 'fail_fast') {
    if (!isInt(form.max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds)) e.max_wait_seconds = 'waitInvalid'
    if (form.wait_depth_mode === 'pct') {
      if (!isInt(form.wait_depth_value, 0, QOS_LIMITS.maxWaitDepthPct)) e.wait_depth_value = 'waitDepthPctInvalid'
    } else if (!isInt(form.wait_depth_value, 0, 1_000_000)) {
      e.wait_depth_value = 'waitDepthFixedInvalid'
    }
  }
  if (!props.editing?.is_default) {
    if (!isInt(form.min_pct, 0, 100)) e.min_pct = 'minPctInvalid'
    else if ((!props.editing || props.editing.enabled) && Number(form.min_pct) > remainingMinPct.value) e.min_pct = 'minPctExceeded'
  }
  const minVal = props.editing?.is_default ? previewDefaultPct.value : Number(form.min_pct)
  if (!isInt(form.max_pct, 0, 100) || (Number.isFinite(minVal) && Number(form.max_pct) < minVal)) e.max_pct = 'maxPctInvalid'
  if (!isInt(form.per_key_max, 0, 1_000_000)) e.per_key_max = 'nonNegInt'
  if (!isInt(form.per_user_max, 0, 1_000_000)) e.per_user_max = 'nonNegInt'
  if (!isInt(form.profile_isl, 0, 1_000_000)) e.profile_isl = 'nonNegInt'
  if (!isInt(form.profile_osl, 0, 1_000_000)) e.profile_osl = 'nonNegInt'
  if (!isInt(form.profile_cache_hit_pct, 0, 100)) e.profile_cache_hit_pct = 'pctInvalid'
  const multRaw = form.billing_multiplier.trim()
  if (!/^\d+(?:\.\d{1,2})?$/.test(multRaw) || !isQoSBillingMultiplier(Number(multRaw))) e.billing_multiplier = 'billingMultiplierInvalid'
  return e
}

async function submit(andBind: boolean): Promise<void> {
  if (submitting.value) return
  const e = validate()
  if (Object.keys(e).length) {
    errors.value = e
    const advKeys = ['wait_depth_value', 'per_key_max', 'per_user_max', 'group_tag', 'profile_isl', 'profile_osl', 'profile_cache_hit_pct']
    if (advKeys.some((k) => k in e)) advancedOpen.value = true
    if (['profile_isl', 'profile_osl', 'profile_cache_hit_pct'].some((k) => k in e)) planningOpen.value = true
    return
  }
  const waitSec = isInt(form.max_wait_seconds, QOS_LIMITS.minWaitSeconds, QOS_LIMITS.maxWaitSeconds) ? Number(form.max_wait_seconds.trim()) : 10
  const wdVal =
    form.wait_depth_mode === 'pct'
      ? isInt(form.wait_depth_value, 0, QOS_LIMITS.maxWaitDepthPct)
        ? Number(form.wait_depth_value.trim())
        : 50
      : isInt(form.wait_depth_value, 0, 1_000_000)
        ? Number(form.wait_depth_value.trim())
        : 0
  const base = {
    name: form.name.trim(),
    group_tag: form.group_tag.trim(),
    description: form.description.trim(),
    template_id: form.template_id,
    priority: form.priority,
    max_wait_seconds: waitSec,
    wait_depth_mode: form.wait_depth_mode,
    wait_depth_value: wdVal,
    overflow_mode: form.overflow_mode,
    max_pct: Number(form.max_pct.trim()),
    hard_reserve: form.hard_reserve,
    per_key_max: Number(form.per_key_max.trim()),
    per_user_max: Number(form.per_user_max.trim()),
    routing_policy_id: form.routing_policy_id,
    profile_isl: Number(form.profile_isl.trim()),
    profile_osl: Number(form.profile_osl.trim()),
    profile_cache_hit_pct: Number(form.profile_cache_hit_pct.trim()),
    billing_multiplier: Math.round(Number(form.billing_multiplier.trim()) * 100) / 100
  }
  submitting.value = true
  saveAndBindIntent.value = andBind
  try {
    let saved: QoSQueue
    if (props.editing) {
      saved = await updateQoSQueue(props.editing.id, {
        code: normalizeQueueCode(form.code),
        ...(props.editing.is_default ? {} : { min_pct: Number(form.min_pct.trim()) }),
        ...base
      })
      toast.success(t('qos.toast.queueSaved'))
    } else {
      saved = await createQoSQueue({
        code: normalizeQueueCode(form.code),
        min_pct: Number(form.min_pct.trim()),
        enabled: true,
        ...base
      })
      toast.success(t('qos.toast.queueCreated'))
    }
    if (andBind) emit('saved-and-bind', saved)
    else emit('saved', saved)
  } catch (err) {
    const reason = errorKey(err)
    const field = ((err as ApiError).data as { field?: string } | undefined)?.field ?? ''
    if (reason === 'GATEX_QOS_QUEUE_CODE_TAKEN') errors.value = { code: 'codeTaken' }
    else if (reason === 'GATEX_QOS_QUEUE_NAME_TAKEN') errors.value = { name: 'nameTaken' }
    else if (reason === 'GATEX_QOS_MIN_PCT_EXCEEDED') errors.value = { min_pct: 'minPctExceeded' }
    else if (reason === 'GATEX_QOS_INVALID_INPUT' && field === 'min_pct') errors.value = { min_pct: 'minPctInvalid' }
    else if (reason === 'GATEX_QOS_INVALID_INPUT' && field === 'max_pct') errors.value = { max_pct: 'maxPctInvalid' }
    else if (reason === 'GATEX_QOS_INVALID_INPUT' && field === 'billing_multiplier') errors.value = { billing_multiplier: 'billingMultiplierInvalid' }
    else toast.error(errorMessage(err))
  } finally {
    submitting.value = false
    saveAndBindIntent.value = false
  }
}

function requestClose(): void {
  if (submitting.value) return
  if (isDirty()) confirmDiscard.value = true
  else emit('close')
}

function discard(): void {
  confirmDiscard.value = false
  emit('close')
}
</script>
