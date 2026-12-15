import { describe, expect, it } from 'vitest'
import { i18n } from '@/i18n'
import { menuAnswer } from '@/portal/__tests__/menuFixture'
import type { PortalMenuEntry } from '@/api/portalMenu'

type Entry = PortalMenuEntry & { label_key?: string }

function leafItems(items: Entry[]): Entry[] {
  return items.flatMap((item) => (item.children ? leafItems(item.children as Entry[]) : [item]))
}

describe('AIStack portal header descriptions', () => {
  it('resolves a navDesc key for every AIStack menu label', () => {
    // The authored menu (portal_menu.json) names each entry by its nav.* key; the sidebar itself now keys entries by
    // their menu key and takes the names from the server's labels, so the nav.* key is read from the authored file.
    const leaves = leafItems(menuAnswer('platform_admin') as Entry[]).filter((item) => String(item.label_key).startsWith('nav.aistack'))
    expect(leaves.length).toBeGreaterThan(0)
    for (const leaf of leaves) {
      const descKey = String(leaf.label_key).replace(/^nav\./, 'navDesc.')
      expect(i18n.global.te(descKey), `${descKey} should exist`).toBe(true)
    }
  })

  it('uses the AIStack source description for GPU instances', () => {
    expect(i18n.global.t('navDesc.aistackGpuInstances')).toBe('全平台 GPU 实例')
  })
})
