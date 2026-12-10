import { describe, expect, it, vi } from 'vitest'
import { createTicketProvider } from '../ssoTicket'

function ticket(token: string, expiresAt: number) {
  return { token, expires_at: new Date(expiresAt).toISOString() }
}

describe('createTicketProvider', () => {
  it('reuses a ticket until 30s before it expires', async () => {
    let now = 1_000_000
    const issue = vi.fn()
      .mockResolvedValueOnce(ticket('a', now + 300_000))
      .mockResolvedValueOnce(ticket('b', now + 600_000))
    const get = createTicketProvider(() => 1, issue, () => now)

    await expect(get()).resolves.toBe('a')
    now += 269_000
    await expect(get()).resolves.toBe('a')
    now += 2_000
    await expect(get()).resolves.toBe('b')
    expect(issue).toHaveBeenCalledTimes(2)
  })

  it('asks again when forced or when the team selection changed', async () => {
    let member = 1
    const issue = vi.fn()
      .mockResolvedValueOnce(ticket('m1', Date.now() + 300_000))
      .mockResolvedValueOnce(ticket('m1-forced', Date.now() + 300_000))
      .mockResolvedValueOnce(ticket('m2', Date.now() + 300_000))
    const get = createTicketProvider(() => member, issue)

    await expect(get()).resolves.toBe('m1')
    await expect(get({ force: true })).resolves.toBe('m1-forced')
    member = 2
    await expect(get()).resolves.toBe('m2')
  })

  it('answers "" while SSO is off (404) and asks again a minute later', async () => {
    let now = 1_000_000
    const issue = vi.fn()
      .mockRejectedValueOnce({ status: 404 })
      .mockResolvedValueOnce(ticket('on', now + 600_000))
    const get = createTicketProvider(() => 1, issue, () => now)

    await expect(get()).resolves.toBe('')
    await expect(get()).resolves.toBe('')
    expect(issue).toHaveBeenCalledTimes(1)
    now += 61_000
    await expect(get()).resolves.toBe('on')
  })

  it('shares one request between concurrent callers and does not cache a failure', async () => {
    const issue = vi.fn()
      .mockRejectedValueOnce(new Error('down'))
      .mockResolvedValueOnce(ticket('ok', Date.now() + 300_000))
    const get = createTicketProvider(() => 1, issue)

    const [a, b] = await Promise.allSettled([get(), get()])
    expect(a.status).toBe('rejected')
    expect(b.status).toBe('rejected')
    expect(issue).toHaveBeenCalledTimes(1)
    await expect(get()).resolves.toBe('ok')
  })
})
