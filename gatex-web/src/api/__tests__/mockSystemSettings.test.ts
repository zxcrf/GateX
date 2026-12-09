import { beforeEach, describe, expect, it } from 'vitest'
import { getPublicSettings, getSystemSwitches, setSystemSwitches } from '../settings'
import { mockFlags, setMockLockedSwitches } from '../mock/adminData'
import { http } from '../http'
import { loginAs } from '@/views/keys/__tests__/helpers'

const fails = async (p: Promise<unknown>, status: number, reason?: string) => {
  const e = (await p.then(() => null, (x: unknown) => x)) as { status: number; reason?: string } | null
  expect(e).not.toBeNull()
  expect(e!.status).toBe(status)
  if (reason !== undefined) expect(e!.reason ?? '').toBe(reason)
}

beforeEach(async () => {
  await loginAs('admin@gatex.dev')
})

describe('mock /gatex/admin/settings matches httpapi/handlers_settings.go', () => {
  it('reads the four whitelisted switches and the ones the server config locks', async () => {
    expect(await getSystemSwitches()).toEqual({
      values: { model_plaza_enabled: true, ops_monitoring_enabled: true, allow_user_view_error_requests: true, gatex_managed_mode: false },
      locked: []
    })
    setMockLockedSwitches(['ops_monitoring_enabled'])
    expect((await getSystemSwitches()).locked).toEqual(['ops_monitoring_enabled'])
  })

  it('writes only the keys sent and answers the switches after the write; the public settings follow', async () => {
    expect((await setSystemSwitches({ model_plaza_enabled: false })).values).toEqual({
      model_plaza_enabled: false,
      ops_monitoring_enabled: true,
      allow_user_view_error_requests: true,
      gatex_managed_mode: false
    })
    expect(mockFlags().payment_enabled).toBe(true)
    expect((await setSystemSwitches({ allow_user_view_error_requests: false })).values).toMatchObject({ model_plaza_enabled: false, allow_user_view_error_requests: false })
    expect(await getPublicSettings()).toMatchObject({ model_plaza_enabled: false, allow_user_view_error_requests: false })
  })

  it('refuses an empty body, an unknown key and a value that is not a boolean', async () => {
    for (const body of [{}, { payment_enabled: true }, { model_plaza_enabled: 'true' }, { model_plaza_enabled: null }]) {
      await fails(http.patch('/gatex/admin/settings', body), 400, 'GATEX_INVALID_REQUEST')
    }
    expect(mockFlags().model_plaza_enabled).toBe(true)
  })

  it('a non-administrator is refused', async () => {
    await loginAs('alice@gatex.dev')
    await fails(getSystemSwitches(), 403)
    await fails(setSystemSwitches({ model_plaza_enabled: false }), 403)
  })
})
