import { afterEach, describe, expect, it } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import GxDateTimeRangePicker from '../GxDateTimeRangePicker.vue'
import { addDays, localInput, startOfDay } from '@/views/dashboard/dashboardRange'
import { $, $$, cleanup, esc, flush, mountReal } from './real'

afterEach(cleanup)

interface Change {
  startDate: string
  endDate: string
  preset: string | null
}
type Event = ['start', string] | ['end', string] | ['change', Change] | ['cancel']

/** A host that records every event the picker emits, in order. Extra props (hourPrecision, granularity, …) pass through. */
function host(startDate: string, endDate: string, extra: Record<string, unknown> = {}): Event[] {
  const events: Event[] = []
  const start = ref(startDate)
  const end = ref(endDate)
  const Host = defineComponent({
    setup: () => () =>
      h(GxDateTimeRangePicker, {
        startDate: start.value,
        endDate: end.value,
        ...extra,
        'onUpdate:startDate': (v: string) => {
          start.value = v
          events.push(['start', v])
        },
        'onUpdate:endDate': (v: string) => {
          end.value = v
          events.push(['end', v])
        },
        onChange: (r: Change) => events.push(['change', r]),
        onCancel: () => events.push(['cancel'])
      })
  })
  mountReal(Host)
  return events
}

const open = async () => {
  $('.date-time-trigger')!.click()
  await flush()
}
const day = (side: string, date: string) => $(`.date-time-side[data-side="${side}"] [data-date="${date}"]`)!
const hour = (side: string, h: string) => $(`.date-time-side[data-side="${side}"] [data-hour="${h}"]`)!

/** Flip the side's month back/forward until the wanted cell is drawn (its day may be in another month).
 *  The check is scoped to the side: the other side's grid can already hold the same date (its month is
 *  ahead), which must not stop this side from flipping to it. */
async function reveal(side: string, selector: string) {
  const inSide = `.date-time-side[data-side="${side}"] ${selector}`
  for (let i = 0; i < 24 && !$(inSide); i++) {
    $(`.date-time-side[data-side="${side}"] .date-time-nav-next`)!.click()
    await flush()
  }
  for (let i = 0; i < 24 && !$(inSide); i++) {
    $(`.date-time-side[data-side="${side}"] .date-time-nav-prev`)!.click()
    await flush()
  }
}

/** Whole days around today in the SERVER zone: deterministic windows, whatever the zone and the real clock. */
const dayAgo = (n: number) => localInput(new Date(addDays(Date.now(), n))).slice(0, 10)

describe('GxDateTimeRangePicker', () => {
  it('opens the antd-style panel on the trigger click with role=dialog and aria-expanded', async () => {
    host(`${dayAgo(-30)}T08:00`, `${dayAgo(-28)}T12:00`)
    const trigger = $('.date-time-trigger')!
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    expect(trigger.textContent).toContain(`${dayAgo(-30)} 08:00`)
    expect($('.date-time-dropdown')).toBeNull()
    await open()
    expect($('.date-time-dropdown')).not.toBeNull()
    expect($('.date-time-dropdown')!.getAttribute('role')).toBe('dialog')
    expect(trigger.getAttribute('aria-expanded')).toBe('true')
    // two columns, each with a calendar and an hour column
    expect($$('.date-time-side').length).toBe(2)
    expect($('.date-time-hours')).not.toBeNull()
  })

  it('Esc and an outside click close the panel without emitting anything', async () => {
    const events = host(`${dayAgo(-30)}T08:00`, `${dayAgo(-28)}T12:00`)
    await open()
    esc()
    await flush()
    expect($('.date-time-dropdown')).toBeNull()
    await open()
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await flush()
    expect($('.date-time-dropdown')).toBeNull()
    expect(events).toEqual([])
  })

  it('picking a day and an hour sets the end on the hour; apply emits the server-zone strings', async () => {
    const startDay = dayAgo(-30)
    const endDay = dayAgo(-28)
    const endDay2 = dayAgo(-27)
    const events = host(`${startDay}T08:00`, `${endDay}T12:00`)
    await open()
    hour('start', '09').click()
    await flush()
    day('end', endDay2).click()
    await flush()
    hour('end', '15').click()
    await flush()
    $('.date-time-apply')!.click()
    await flush()
    expect(events).toEqual([
      ['start', `${startDay}T09:00`],
      ['end', `${endDay2}T15:00`],
      ['change', { startDate: `${startDay}T09:00`, endDate: `${endDay2}T15:00`, preset: null }]
    ])
    expect($('.date-time-dropdown')).toBeNull()
  })

  it('a picked day alone keeps the end on the hour (snap on apply)', async () => {
    const startDay = dayAgo(-30)
    const endDay = dayAgo(-28)
    const endDay2 = dayAgo(-27)
    const events = host(`${startDay}T08:00`, `${endDay}T12:00`)
    await open()
    day('end', endDay2).click()
    await flush()
    $('.date-time-apply')!.click()
    await flush()
    expect(events).toEqual([
      ['start', `${startDay}T08:00`],
      ['end', `${endDay2}T12:00`],
      ['change', { startDate: `${startDay}T08:00`, endDate: `${endDay2}T12:00`, preset: null }]
    ])
  })

  it('a future start shows the rangeFuture message and blocks apply', async () => {
    host(`${dayAgo(-30)}T08:00`, `${dayAgo(-28)}T12:00`)
    await open()
    const tomorrow = localInput(new Date(addDays(startOfDay(Date.now()), 1))).slice(0, 10)
    await reveal('start', `[data-date="${tomorrow}"]`)
    day('start', tomorrow).click()
    await flush()
    expect($('.date-time-error')!.textContent).toContain('开始时间不能晚于现在')
    expect(($('.date-time-apply') as HTMLButtonElement).disabled).toBe(true)
    // the message also survives a re-render of the grid
    await flush()
    expect($('.date-time-error')!.textContent).toContain('开始时间不能晚于现在')
  })

  it('an end before the start shows the rangeOrder message and blocks apply', async () => {
    const startDay = dayAgo(-3)
    const before = dayAgo(-4)
    host(`${startDay}T08:00`, `${dayAgo(-1)}T12:00`)
    await open()
    await reveal('end', `[data-date="${before}"]`)
    day('end', before).click()
    await flush()
    expect($('.date-time-error')!.textContent).toContain('结束时间必须晚于开始时间')
    expect(($('.date-time-apply') as HTMLButtonElement).disabled).toBe(true)
  })

  it('a window longer than maxRangeDays shows the rangeTooLong message and blocks apply', async () => {
    host(`${dayAgo(-100)}T00:00`, `${dayAgo(-6)}T00:00`)
    await open()
    expect($('.date-time-error')!.textContent).toContain('时间范围不能超过 93 天')
    expect(($('.date-time-apply') as HTMLButtonElement).disabled).toBe(true)
  })

  it('an end at or after now is an open window: valid, apply enabled, with the up-to-now hint', async () => {
    host(`${dayAgo(-3)}T08:00`, `${localInput(new Date(addDays(startOfDay(Date.now()), 1))).slice(0, 10)}T00:00`)
    await open()
    expect($('.date-time-error')).toBeNull()
    expect(($('.date-time-apply') as HTMLButtonElement).disabled).toBe(false)
    expect($('.date-time-hint')!.textContent).toContain('运行至当前时间')
  })

  it('apply with no change closes quietly (nothing emitted)', async () => {
    const events = host(`${dayAgo(-30)}T08:00`, `${dayAgo(-28)}T12:00`)
    await open()
    $('.date-time-apply')!.click()
    await flush()
    expect($('.date-time-dropdown')).toBeNull()
    expect(events).toEqual([])
  })

  it('cancel emits cancel and closes', async () => {
    const events = host(`${dayAgo(-30)}T08:00`, `${dayAgo(-28)}T12:00`)
    await open()
    $('.date-time-cancel')!.click()
    await flush()
    expect(events).toEqual([['cancel']])
    expect($('.date-time-dropdown')).toBeNull()
  })

  it('typing a valid YYYY-MM-DD HH:mm into the start input commits it: the calendar flips and apply emits it', async () => {
    const farStart = dayAgo(-90)
    const typedStart = `${dayAgo(-35)} 09:30` // earlier than the end, in the past: a valid window
    const events = host(`${farStart}T08:00`, `${dayAgo(-28)}T12:00`, { hourPrecision: false })
    await open()
    const input = $('[data-test="date-time-start-input"]') as HTMLInputElement
    expect(input.value).toBe(`${farStart} 08:00`)
    input.value = typedStart
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flush()
    // the calendar shows the typed month (the start was three months back before)
    const ym = typedStart.slice(0, 7)
    expect($('[data-test="date-time-month-start"]')!.textContent).toBe(`${ym.slice(0, 4)}年${Number(ym.slice(5, 7))}月`)
    expect(input.value).toBe(typedStart)
    $('.date-time-apply')!.click()
    await flush()
    expect(events).toEqual([
      ['start', `${dayAgo(-35)}T09:30`],
      ['end', `${dayAgo(-28)}T12:00`],
      ['change', { startDate: `${dayAgo(-35)}T09:30`, endDate: `${dayAgo(-28)}T12:00`, preset: null }]
    ])
  })

  it('typing with seconds is floored to the minute before applying', async () => {
    const startDay = dayAgo(-30)
    const events = host(`${startDay}T08:00`, `${dayAgo(-28)}T12:00`, { hourPrecision: false })
    await open()
    const input = $('[data-test="date-time-start-input"]') as HTMLInputElement
    input.value = `${startDay} 08:30:59`
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flush()
    expect(input.value).toBe(`${startDay} 08:30`)
    $('.date-time-apply')!.click()
    await flush()
    expect(events).toEqual([
      ['start', `${startDay}T08:30`],
      ['end', `${dayAgo(-28)}T12:00`],
      ['change', { startDate: `${startDay}T08:30`, endDate: `${dayAgo(-28)}T12:00`, preset: null }]
    ])
  })

  it('typing garbage and blurring reverts the input and never emits or corrupts state', async () => {
    const startDay = dayAgo(-30)
    const events = host(`${startDay}T08:00`, `${dayAgo(-28)}T12:00`)
    await open()
    const input = $('[data-test="date-time-start-input"]') as HTMLInputElement
    for (const garbage of ['not a date', '2026-13-40 99:99']) {
      input.value = garbage
      input.dispatchEvent(new Event('input', { bubbles: true }))
      await flush()
      input.dispatchEvent(new Event('blur'))
      await flush()
      expect(input.value).toBe(`${startDay} 08:00`)
    }
    expect(events).toEqual([])
    // the panel state is intact: apply with no change closes quietly
    $('.date-time-apply')!.click()
    await flush()
    expect($('.date-time-dropdown')).toBeNull()
    expect(events).toEqual([])
  })

  it('typing syncs the hour column: the typed hour becomes the selected pill', async () => {
    const startDay = dayAgo(-30)
    host(`${startDay}T08:00`, `${dayAgo(-28)}T12:00`)
    await open()
    const input = $('[data-test="date-time-start-input"]') as HTMLInputElement
    input.value = `${startDay} 07:00`
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flush()
    expect($('.date-time-side[data-side="start"] .date-time-hour.is-selected')!.getAttribute('data-hour')).toBe('07')
    expect($('.date-time-side[data-side="end"] .date-time-hour.is-selected')!.getAttribute('data-hour')).toBe('12')
  })

  it('accepts the T separator (YYYY-MM-DDTHH:mm) as well as a space', async () => {
    const events = host(`${dayAgo(-30)}T08:00`, `${dayAgo(-28)}T12:00`, { hourPrecision: false })
    await open()
    const input = $('[data-test="date-time-start-input"]') as HTMLInputElement
    input.value = `${dayAgo(-35)}T10:00`
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flush()
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flush()
    $('.date-time-apply')!.click()
    await flush()
    expect(events[2]).toEqual(['change', { startDate: `${dayAgo(-35)}T10:00`, endDate: `${dayAgo(-28)}T12:00`, preset: null }])
  })
})
