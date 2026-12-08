import { RouterView } from 'vue-router'
import type { Component } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { $, $$, mountReal } from '@/components/base/__tests__/real'
import { loginAs, makeRouter, waitFor } from '@/views/keys/__tests__/helpers'

export { answered, captureRequests, spyConsole, waitFor } from '@/views/keys/__tests__/helpers'
export { loginAs }

export const click = (el: Element | null | undefined) => {
  if (!el) throw new Error('element not found')
  ;(el as HTMLElement).click()
}
export const setInput = (el: HTMLInputElement | HTMLTextAreaElement | null, v: string) => {
  if (!el) throw new Error('input not found')
  el.value = v
  el.dispatchEvent(new Event('input', { bubbles: true }))
}
export const btn = (text: string, root: ParentNode = document) => [...root.querySelectorAll('button')].find((b) => b.textContent!.trim() === text)

/** Log in, then mount `view` on `path` with the real router and pinia. */
export async function mountView(view: Component, path: string, email: string, index = 0, url = path, setup?: () => Promise<void>) {
  const { pinia, session } = await loginAs(email, index)
  // After the (state-resetting) login, before the page mounts: seed extra data through the API.
  if (setup) await setup()
  const router = await makeRouter(view, path, url)
  const w = mountReal(RouterView, { global: { plugins: [router, pinia] } })
  await flushPromises()
  return { w, router, session }
}

export const menuItem = async (rowMore: Element, label: string) => {
  click(rowMore)
  await waitFor(() => $$('[role=menuitem]').length > 0)
  const item = $$('[role=menuitem]').find((e) => (e.querySelector('.truncate')?.textContent ?? e.textContent)!.trim() === label)
  if (!item) throw new Error(`menu item ${label} not found: ${$$('[role=menuitem]').map((e) => e.textContent).join(',')}`)
  return item
}

export const pickOption = async (triggerId: string, label: string) => {
  click(document.getElementById(triggerId))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.trim().endsWith(label) || o.textContent!.trim() === label))
}

/** Press the item of a segmented switch (found by its data-test) that reads `label`. */
export const pickSegment = async (testId: string, label: string) => {
  click($$(`[data-test=${testId}] button`).find((b) => b.textContent!.trim() === label))
}

export { $, $$ }
