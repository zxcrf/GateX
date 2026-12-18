import type { CatalogModel } from '@/api/autoRouter'

/** 候选池选择器里的模型名：显示名优先，没有就退回模型 code；平台附在后面便于区分同名模型。 */
export function catalogLabel(m: CatalogModel): string {
  const name = m.display_name || m.code
  return m.platform ? `${name} · ${m.platform}` : name
}
