import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { getPortalMenu, type PortalMenuEntry } from '@/api/portalMenu'
import { i18n } from '@/i18n'
import { toMenuItems } from './menu'

/** Wait after a failed read: 3 s, doubling up to a minute. */
export const MENU_RETRY_BASE_MS = 3000
export const MENU_RETRY_MAX_MS = 60000

/** The Portal's menu, read from the server for the signed-in identity. Empty until it has answered. */
export const usePortalMenuStore = defineStore('portalMenu', () => {
  const entries = ref<PortalMenuEntry[]>([])
  const items = computed(() => toMenuItems(entries.value, i18n.global.locale.value))
  const loading = ref(false)
  let generation = 0
  let failures = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  async function read(mine: number): Promise<void> {
    try {
      const response = await getPortalMenu()
      if (mine !== generation) return
      entries.value = response
      if (mine === generation) loading.value = false
    } catch {
      if (mine !== generation) return
      // Retry until it answers: loading stays true through the wait so the shell keeps the skeleton.
      const wait = Math.min(MENU_RETRY_BASE_MS * 2 ** failures++, MENU_RETRY_MAX_MS)
      timer = setTimeout(() => void read(mine), wait)
    }
  }

  /** Drop the menu and any read under way: the previous identity's entries must not stay on screen. */
  function clear(): void {
    generation++
    failures = 0
    clearTimeout(timer)
    entries.value = []
    loading.value = false
  }

  /** Read the menu of the current identity (called again when it changes). */
  function load(): Promise<void> {
    clear()
    loading.value = true
    return read(generation)
  }

  return { entries, items, loading, load, clear }
})
