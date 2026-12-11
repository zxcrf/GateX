import { inject, type InjectionKey, type Ref } from 'vue'

/**
 * The place at the right of the top bar, before the bell, where a page may put a control of its own (仪表盘's 全平台 /
 * 团队 / 我的): AppLayout provides it, TopBar fills it with its element once laid out, TopBarSlot teleports into it.
 * Outside the app layout (a page mounted alone) there is none, and the control stays where the page put it.
 */
export const TOP_BAR_SLOT: InjectionKey<Ref<HTMLElement | null>> = Symbol('top-bar-slot')

export const useTopBarSlot = (): Ref<HTMLElement | null> | null => inject(TOP_BAR_SLOT, null)
