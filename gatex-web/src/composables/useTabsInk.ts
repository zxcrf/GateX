import { nextTick, onBeforeUnmount, onMounted, watch, type Ref, type WatchSource } from 'vue'

/**
 * antd 滑动指示器(ink bar / Segmented thumb):让容器内的指示元素平滑滑到选中项(0.3s,同 antd motionDurationSlow)。
 * 用法:容器元素加 `ref="tabsRef"` 与 `position: relative`,内部放 `<span class="gx-tabs-ink" aria-hidden="true" />`
 * (Segmented 用 `gx-segmented-thumb`),选中态变化时把 deps 传进来(如 activeTab ref / route.path 计算属性)。
 * 首次进入时静默定位(不带过渡),避免从左上角滑入的突兀开场。
 */
export function useTabsInk(
  tablist: Ref<HTMLElement | null>,
  deps: WatchSource[] = [],
  inkSelector = '.gx-tabs-ink',
  staticClass = 'gx-tabs-ink-static',
  opts: { thumbingClass?: string } = {}
) {
  const clearThumbing = () => tablist.value?.classList.remove(opts.thumbingClass ?? '')

  const position = () => {
    const host = tablist.value
    if (!host) return
    const ink = host.querySelector<HTMLElement>(inkSelector)
    const active =
      host.querySelector<HTMLElement>('.gx-tab.is-selected') ??
      host.querySelector<HTMLElement>('.is-selected') ??
      host.querySelector<HTMLElement>('[aria-current="page"]')
    if (!ink) return
    if (!active) {
      ink.style.opacity = '0'
      return
    }
    ink.style.opacity = ''
    ink.style.width = `${active.offsetWidth}px`
    ink.style.transform = `translateX(${active.offsetLeft}px)`
  }

  const first = async () => {
    const ink = tablist.value?.querySelector<HTMLElement>(inkSelector)
    if (!ink) return
    ink.classList.add(staticClass)
    await nextTick()
    position()
    requestAnimationFrame(() => requestAnimationFrame(() => ink.classList.remove(staticClass)))
  }

  watch(deps, async () => {
    await nextTick()
    // 值变化=带动画滑动:挂上 thumbing 标记(antd 滑块临时存在时抑制非选中项 hover 底色,防覆盖)
    if (opts.thumbingClass) tablist.value?.classList.add(opts.thumbingClass)
    position()
    window.setTimeout(clearThumbing, 320) // 与 0.3s 过渡同步
  })
  onMounted(() => {
    window.addEventListener('resize', position)
    void first()
  })
  onBeforeUnmount(() => window.removeEventListener('resize', position))

  return { position }
}
