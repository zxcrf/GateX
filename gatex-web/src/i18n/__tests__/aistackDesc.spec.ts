import { describe, expect, it } from 'vitest'
import { i18n } from '@/i18n'
import { portalMenu } from '@/portal/menu'
import type { MenuItem } from '@/navigation/menu'

function leafItems(items: MenuItem[]): MenuItem[] {
  return items.flatMap((item) => (item.children ? leafItems(item.children) : [item]))
}

describe('AIStack portal header descriptions', () => {
  it('resolves a navDesc key for every AIStack menu label', () => {
    const leaves = leafItems(portalMenu).filter((item) => String(item.labelKey).startsWith('nav.aistack'))
    expect(leaves.length).toBeGreaterThan(0)
    for (const leaf of leaves) {
      const descKey = String(leaf.labelKey).replace(/^nav\./, 'navDesc.')
      expect(i18n.global.te(descKey), `${descKey} should exist`).toBe(true)
    }
  })

  it('uses the AIStack source description for GPU instances', () => {
    expect(i18n.global.t('navDesc.aistackGpuInstances')).toBe('全平台 GPU 实例')
  })
})
