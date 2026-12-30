/**
 * The antd Tooltip of AIStack's icon-only buttons (DataTableActions wraps every icon action in
 * `<Tooltip title={label}>`; copy and toolbar icons the same): a dark bubble above the button with a rounded arrow,
 * shown 100 ms after the pointer arrives (antd mouseEnterDelay) or when the button takes keyboard focus, hidden 100 ms
 * after it leaves (mouseLeaveDelay).
 *
 * One delegated listener on the document serves every trigger, so callers change nothing:
 *   - any `.gx-btn-icon-only` (GxButton without a label, CopyButton, hand-written icon buttons) and any element with
 *     a non-empty `data-gx-tooltip`;
 *   - the text is `data-gx-tooltip`, else `title`, else `aria-label`; `data-gx-tooltip=""` opts an element out;
 *   - no bubble while the trigger's own popup is open (an `aria-haspopup` trigger with `aria-expanded="true"`, e.g. the
 *     ⋮ menu); a disclosure toggle whose `aria-expanded` just mirrors a persistent state keeps its tooltip.
 * While the bubble is up the trigger's `title` waits in `data-gx-title` (the browser would draw its own bubble as well)
 * and comes back when the bubble goes; at rest the DOM keeps its `title`.
 */

const TRIGGER = '.gx-btn-icon-only, [data-gx-tooltip]'
const SHOW_DELAY = 100
const HIDE_DELAY = 100
/** antd Tooltip placement offset: half the 16px arrow + marginXXS. */
const GAP = 12
const EDGE = 4

let installed = false
let bubble: HTMLDivElement | null = null
let inner: HTMLDivElement | null = null
let active: HTMLElement | null = null
let pending: HTMLElement | null = null
let showTimer: ReturnType<typeof setTimeout> | undefined
let hideTimer: ReturnType<typeof setTimeout> | undefined
let watcher: MutationObserver | null = null
/** The pointer the bubble follows; the keyboard path has none and centres on the trigger instead. */
let pointerX = 0
let pointerY = 0

function triggerOf(target: EventTarget | null): HTMLElement | null {
  return target instanceof Element ? (target.closest(TRIGGER) as HTMLElement | null) : null
}

function textOf(el: HTMLElement): string {
  if (el.hasAttribute('data-gx-tooltip')) return el.getAttribute('data-gx-tooltip')!.trim()
  return (el.getAttribute('title') || el.getAttribute('data-gx-title') || el.getAttribute('aria-label') || '').trim()
}

/** Park the native title so the browser does not draw its own bubble too; keep the accessible name meanwhile. */
function park(el: HTMLElement) {
  const title = el.getAttribute('title')
  if (title === null) return
  el.setAttribute('data-gx-title', title)
  el.removeAttribute('title')
  if (!el.hasAttribute('aria-label') && !el.textContent?.trim()) {
    el.setAttribute('aria-label', title)
    el.setAttribute('data-gx-title-label', '')
  }
}

function unpark(el: HTMLElement) {
  const title = el.getAttribute('data-gx-title')
  if (title === null) return
  if (!el.hasAttribute('title')) el.setAttribute('title', title)
  el.removeAttribute('data-gx-title')
  if (el.hasAttribute('data-gx-title-label')) {
    el.removeAttribute('aria-label')
    el.removeAttribute('data-gx-title-label')
  }
}

function ensureBubble(): HTMLDivElement {
  if (!bubble) {
    bubble = document.createElement('div')
    bubble.className = 'gx-tooltip gx-icon-tooltip'
    bubble.setAttribute('role', 'tooltip')
    bubble.id = 'gx-icon-tooltip'
    bubble.dataset.test = 'icon-tooltip'
    inner = document.createElement('div')
    const arrow = document.createElement('div')
    arrow.className = 'gx-tooltip-arrow'
    bubble.append(inner, arrow)
  }
  if (!bubble.isConnected) document.body.append(bubble)
  return bubble
}

function rendered(el: HTMLElement): boolean {
  return el.isConnected && el.getClientRects().length > 0
}

function place() {
  if (!active || !bubble) return
  if (!rendered(active)) return hide()
  const r = active.getBoundingClientRect()
  const w = bubble.offsetWidth
  const h = bubble.offsetHeight
  // 鼠标悬停/移动:气泡跟着指针走(上方居中,靠边时收进视口,箭头指光标);键盘聚焦无指针时退回元素居中。
  if (pointerX > 0 && pointerY > 0) {
    const left = Math.max(EDGE, Math.min(pointerX - w / 2, window.innerWidth - w - EDGE))
    const below = pointerY - GAP - h < EDGE
    bubble.dataset.placement = below ? 'bottom' : 'top'
    bubble.style.left = `${left}px`
    bubble.style.top = `${below ? pointerY + GAP : pointerY - GAP - h}px`
    bubble.style.setProperty('--gx-tooltip-arrow-x', `${Math.max(8, Math.min(pointerX - left, w - 8))}px`)
    return
  }
  const centre = r.left + r.width / 2
  const below = r.top - GAP - h < EDGE
  const left = Math.max(EDGE, Math.min(centre - w / 2, window.innerWidth - w - EDGE))
  bubble.dataset.placement = below ? 'bottom' : 'top'
  bubble.style.left = `${left}px`
  bubble.style.top = `${below ? r.bottom + GAP : r.top - GAP - h}px`
  // the arrow keeps pointing at the trigger when the bubble is pushed in from the viewport edge
  bubble.style.setProperty('--gx-tooltip-arrow-x', `${Math.max(8, Math.min(centre - left, w - 8))}px`)
}

/** A popup trigger (⋮ menu, select, picker) with its popup open; not a disclosure toggle's persistent state. */
function popupOpen(el: HTMLElement): boolean {
  return el.hasAttribute('aria-haspopup') && el.getAttribute('aria-expanded') === 'true'
}

function show(el: HTMLElement) {
  if (!rendered(el)) return hide()
  const text = textOf(el)
  if (!text || popupOpen(el)) return
  const b = ensureBubble()
  inner!.textContent = text
  active = el
  b.hidden = false
  b.style.left = '0px'
  b.style.top = '0px'
  place()
  if (active !== el) return
  watcher?.disconnect()
  watcher = new MutationObserver(() => {
    if (active !== el) return
    if (!rendered(el) || popupOpen(el)) return hide()
    // a re-render may bring the title back (a changed label): park it again and follow the text
    if (el.hasAttribute('title')) park(el)
    const next = textOf(el)
    if (!next) return hide()
    if (inner!.textContent !== next) {
      inner!.textContent = next
      place()
    }
  })
  watcher.observe(el, { attributes: true, attributeFilter: ['class', 'title', 'aria-label', 'aria-expanded', 'data-gx-tooltip'] })
}

function hide() {
  clearTimeout(showTimer)
  clearTimeout(hideTimer)
  watcher?.disconnect()
  watcher = null
  for (const el of [active, pending]) if (el) unpark(el)
  active = null
  pending = null
  if (bubble) bubble.hidden = true
}

function enter(el: HTMLElement) {
  clearTimeout(hideTimer)
  if (el === active || el === pending) return
  if (active || pending) hide()
  if (!textOf(el)) return
  pending = el
  park(el)
  showTimer = setTimeout(() => {
    if (pending !== el) return
    show(el)
    pending = null
  }, SHOW_DELAY)
}

function leave() {
  clearTimeout(showTimer)
  if (pending) {
    unpark(pending)
    pending = null
  }
  if (!active) return
  clearTimeout(hideTimer)
  hideTimer = setTimeout(hide, HIDE_DELAY)
}

function focusVisible(el: Element): boolean {
  try {
    return el.matches(':focus-visible')
  } catch {
    return false
  }
}

function onPointerOver(e: PointerEvent) {
  if (e.pointerType === 'touch') return
  pointerX = e.clientX
  pointerY = e.clientY
  const el = triggerOf(e.target)
  if (el) enter(el)
  else if (active || pending) leave()
}

/** The bubble follows the pointer while it is up (a treemap block or an icon button). */
function onPointerMove(e: PointerEvent) {
  if (e.pointerType === 'touch') return
  pointerX = e.clientX
  pointerY = e.clientY
  if (active) place()
}

function onPointerOut(e: PointerEvent) {
  const el = triggerOf(e.target)
  if (!el || (el !== active && el !== pending)) return
  if (e.relatedTarget instanceof Node && el.contains(e.relatedTarget)) return
  leave()
}

function onFocusIn(e: FocusEvent) {
  const el = triggerOf(e.target)
  if (el && focusVisible(el)) enter(el)
}

function onFocusOut(e: FocusEvent) {
  const el = triggerOf(e.target)
  if (el && (el === active || el === pending)) leave()
}

function onKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape' && (active || pending)) hide()
}

/** Start serving icon tooltips (idempotent; GxButton and CopyButton call it when they mount). */
export function installIconTooltips() {
  if (installed || typeof document === 'undefined') return
  installed = true
  document.addEventListener('pointerover', onPointerOver)
  document.addEventListener('pointermove', onPointerMove)
  document.addEventListener('pointerout', onPointerOut)
  document.addEventListener('focusin', onFocusIn)
  document.addEventListener('focusout', onFocusOut)
  document.addEventListener('keydown', onKeyDown)
  window.addEventListener('scroll', place, true)
  window.addEventListener('resize', place)
}

/** Tests: drop any open bubble, timers and the remembered pointer. */
export function resetIconTooltips() {
  pointerX = 0
  pointerY = 0
  hide()
}
