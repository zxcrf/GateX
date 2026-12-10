import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getPortalMenu } from '@/api/portalMenu'
import type { MenuItem } from '@/navigation/menu'
import { toMenuItems } from './menu'

/** Wait after a failed read: 3 s, doubling up to a minute. */
export const MENU_RETRY_BASE_MS = 3000
export const MENU_RETRY_MAX_MS = 60000

/** The Portal's menu, read from the server for the signed-in identity. Empty until it has answered. */
export const usePortalMenuStore = defineStore('portalMenu', () => {
  const items = ref<MenuItem[]>([])
  let generation = 0
  let failures = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  async function read(mine: number): Promise<void> {
    try {
      const entries = await getPortalMenu()
      if (mine !== generation) return
      items.value = toMenuItems(entries)
    } catch {
      if (mine !== generation) return
      const wait = Math.min(MENU_RETRY_BASE_MS * 2 ** failures++, MENU_RETRY_MAX_MS)
      timer = setTimeout(() => void read(mine), wait)
    }
  }

  /** Drop the menu and any read under way: the previous identity's entries must not stay on screen. */
  function clear(): void {
    generation++
    failures = 0
    clearTimeout(timer)
    items.value = []
  }

  /** Read the menu of the current identity (called again when it changes). */
  function load(): Promise<void> {
    clear()
    return read(generation)
  }

  return { items, load, clear }
})
