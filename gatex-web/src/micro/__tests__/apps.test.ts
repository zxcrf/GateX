import { describe, expect, it } from 'vitest'
import { resolveMicroApp } from '../apps'

describe('micro app registry', () => {
  it('defaults to the existing GateX development configuration', () => {
    expect(resolveMicroApp()).toMatchObject({
      name: 'gatex',
      entry: '/',
      basename: '/app/gatex/'
    })
    expect(resolveMicroApp('gatex', false).entry).toBe('/gatex/')
  })

  it('resolves AIStack development and production entries with its Portal basename', () => {
    expect(resolveMicroApp('aistack', true)).toMatchObject({
      name: 'aistack',
      entry: 'http://localhost:3002/app/aistack/micro.html',
      basename: '/app/aistack/'
    })
    expect(resolveMicroApp('aistack', false)).toMatchObject({
      name: 'aistack',
      entry: '/remotes/aistack/micro.html',
      basename: '/app/aistack/'
    })
  })
})
