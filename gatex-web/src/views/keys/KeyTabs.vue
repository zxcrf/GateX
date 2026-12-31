<template>
  <nav v-if="isAdmin" ref="tabsRef" class="gx-tabs gx-tabs-sm gx-tabs-ink-mode" :aria-label="t('nav.keys')" data-test="key-tabs">
    <div v-for="tab in tabs" :key="tab.to" class="flex items-center">
      <RouterLink v-slot="{ href, navigate }" :to="tab.to" custom>
        <a
          :href="href"
          :aria-current="route.path === tab.to ? 'page' : undefined"
          :class="['gx-tab transition-colors', route.path === tab.to && 'is-selected']"
          :data-test="`key-tab-${tab.key}`"
          @click="(e) => onTabClick(e, navigate)"
        >
          <span>{{ tab.label }}</span>
          <GxTooltip v-if="tab.key === 'mine'" :content="t('keys.scope')">
            <template #trigger>
              <span class="cursor-help text-tertiary transition-colors hover:text-brand-500 focus-visible:text-brand-500"><GxIcon name="information" size="14px" /></span>
            </template>
          </GxTooltip>
        </a>
      </RouterLink>
    </div>
    <span class="gx-tabs-ink" aria-hidden="true" />
  </nav>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute } from 'vue-router'
import { GxTooltip } from '@/components/base'
import { useTabsInk } from '@/composables/useTabsInk'
import { GxIcon } from '@/components/icons'
import { useSessionStore } from '@/stores/session'

/**
 * API 密钥 has two views for an administrator: the own keys and the keys of the team's members, each a
 * route with its own role guard. A member has only the own keys, and no tabs.
 */
const { t } = useI18n()
const route = useRoute()
const session = useSessionStore()
const isAdmin = computed(() => session.roles.includes('team_admin') || session.isPlatformAdmin)
const tabs = computed(() => [
  { key: 'mine', to: '/keys', label: t('usage.scope.mine') },
  { key: 'team', to: '/keys/team', label: t('usage.scope.team') }
])
const tabsRef = ref<HTMLElement | null>(null)
useTabsInk(tabsRef, [() => route.path])

/**
 * 双路由页签的滑动:这两个页签是独立路由,整页切换会卸载本组件,ink-bar 无法跨页持续存在。
 * 所以点击时先让 ink 在当前页滑到目标页签(0.3s),滑完再导航;新页面挂载时 ink 已就位,视觉连贯。
 */
let animating = false
function onTabClick(e: MouseEvent, navigate: (ev?: MouseEvent) => void) {
  // 新标签页/中键/修饰键等:交给浏览器(guardEvent 不拦截),直接导航
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) {
    navigate(e)
    return
  }
  const link = e.currentTarget as HTMLAnchorElement
  const host = tabsRef.value
  const bar = host?.querySelector<HTMLElement>('.gx-tabs-ink')
  if (animating || !host || !bar || !link || link.classList.contains('is-selected')) {
    navigate(e)
    return
  }
  // 阻止浏览器默认整页跳转,先滑 ink(0.3s)再走 SPA 的 router.push
  e.preventDefault()
  animating = true
  bar.style.width = `${link.offsetWidth}px`
  bar.style.transform = `translateX(${link.offsetLeft}px)`
  window.setTimeout(() => {
    animating = false
    navigate()
  }, 320) // 与 .gx-tabs-ink 的 0.3s 过渡同步
}
</script>
