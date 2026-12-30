<template>
  <!--
    The one switch between 我的 / 团队 / 全平台 (AIStack DashboardViewTabs: antd Segmented, an icon and a name).
    Compact equal-width items from sm up; below sm each takes its content's width and the switch never exceeds the screen.
    路由型 Segmented:先滑 thumb(0.3s)再走 SPA 导航,与 keys 页签同法。
  -->
  <nav ref="navRef" class="gx-segmented min-w-0 max-w-full self-start" :aria-label="label">
    <span class="gx-segmented-thumb" aria-hidden="true" />
    <RouterLink v-for="s in scopes" :key="s.key" :to="s.to" v-slot="{ href, navigate }" custom>
      <a
        :href="href"
        :aria-current="s.key === current ? 'page' : undefined"
        :class="['gx-segmented-item min-w-0 sm:min-w-[88px]', s.key === current && 'is-selected']"
        :data-test="`scope-${s.key}`"
        @click="(e) => onTabClick(e, navigate)"
      >
        <span class="inline-flex min-w-0 items-center justify-center gap-2 px-1" data-test="scope-item">
          <GxIcon :name="ICONS[s.key]" />
          <span class="truncate">{{ s.label }}</span>
        </span>
      </a>
    </RouterLink>
  </nav>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import { useTabsInk } from '@/composables/useTabsInk'
import { GxIcon, type GxIconName } from '@/components/icons'

export type ScopeKey = 'mine' | 'team' | 'all'

const props = defineProps<{ scopes: Array<{ key: ScopeKey; label: string; to: RouteLocationRaw }>; current: string; label: string }>()

const ICONS: Record<ScopeKey, GxIconName> = { all: 'earth', team: 'group', mine: 'human' }

const navRef = ref<HTMLElement | null>(null)
useTabsInk(navRef, [() => props.current], '.gx-segmented-thumb', 'gx-tabs-ink-static', { thumbingClass: 'gx-segmented-thumbing' })

/**
 * 路由型 Segmented 的滑动:切换是整页路由,thumb 无法跨页存在。点击时先在本页滑到目标项(0.3s),
 * 滑完再 router.push;新页挂载时 thumb 已就位。修饰键/中键交给浏览器直接导航。
 */
let animating = false
function onTabClick(e: MouseEvent, navigate: (ev?: MouseEvent) => void) {
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) {
    navigate(e)
    return
  }
  const link = e.currentTarget as HTMLAnchorElement
  const host = navRef.value
  const thumb = host?.querySelector<HTMLElement>('.gx-segmented-thumb')
  if (animating || !host || !thumb || !link || link.classList.contains('is-selected')) {
    navigate(e)
    return
  }
  e.preventDefault()
  animating = true
  host.classList.add('gx-segmented-thumbing')
  thumb.style.width = `${link.offsetWidth}px`
  thumb.style.transform = `translateX(${link.offsetLeft}px)`
  window.setTimeout(() => {
    animating = false
    host.classList.remove('gx-segmented-thumbing')
    navigate()
  }, 320) // 与 .gx-segmented-thumb 的 0.3s 过渡同步
}
</script>
