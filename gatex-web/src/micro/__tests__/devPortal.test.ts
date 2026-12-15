// @vitest-environment node
import { EventEmitter } from 'node:events'
import { afterEach, beforeEach, describe, expect, it, vi, type MockInstance } from 'vitest'

const spawn = vi.hoisted(() => vi.fn())
vi.mock('node:child_process', () => ({ spawn }))

interface FakeChild extends EventEmitter {
  killed: boolean
  kill: ReturnType<typeof vi.fn>
}

function fakeChild(): FakeChild {
  const child = new EventEmitter() as FakeChild
  child.killed = false
  child.kill = vi.fn(() => {
    child.killed = true
    return true
  })
  return child
}

let exitSpy: MockInstance<typeof process.exit>

async function importLauncher(): Promise<void> {
  // @ts-ignore - plain .mjs launcher, intentionally outside the TS project
  await import('../../../scripts/dev-portal.mjs')
}

beforeEach(() => {
  vi.resetModules()
  spawn.mockReset()
  exitSpy = vi.spyOn(process, 'exit').mockImplementation(() => undefined as never)
})

afterEach(() => {
  vi.useRealTimers()
  exitSpy.mockRestore()
})

describe('dev-portal launcher', () => {
  it('keeps running after a successful micro build and starts preview + host', async () => {
    const build = fakeChild()
    const preview = fakeChild()
    const host = fakeChild()
    spawn.mockReturnValueOnce(build).mockReturnValueOnce(preview).mockReturnValueOnce(host)

    await importLauncher()
    expect(spawn).toHaveBeenCalledTimes(1)

    build.emit('exit', 0)

    expect(spawn).toHaveBeenCalledTimes(3)
    expect(build.kill).not.toHaveBeenCalled()
    expect(preview.kill).not.toHaveBeenCalled()
    expect(host.kill).not.toHaveBeenCalled()
    expect(exitSpy).not.toHaveBeenCalled()
  })

  it('does not pin a preview port on the CLI; the config reads the env var', async () => {
    const build = fakeChild()
    spawn.mockReturnValueOnce(build).mockReturnValueOnce(fakeChild()).mockReturnValueOnce(fakeChild())

    await importLauncher()
    build.emit('exit', 0)

    expect(spawn.mock.calls[1][1].slice(1)).toEqual(['preview', '--config', 'vite.gatex-micro.config.ts'])
    expect(spawn.mock.calls[2][1].slice(1)).toEqual(['--config', 'vite.config.ts'])
  })

  it('shuts everything down when the build fails', async () => {
    vi.useFakeTimers()
    const build = fakeChild()
    spawn.mockReturnValueOnce(build)

    await importLauncher()
    build.emit('exit', 1)

    expect(spawn).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(3000)
    expect(exitSpy).toHaveBeenCalledWith(1)
  })

  it('shuts everything down only when a long-running service exits abnormally', async () => {
    vi.useFakeTimers()
    const build = fakeChild()
    const preview = fakeChild()
    const host = fakeChild()
    spawn.mockReturnValueOnce(build).mockReturnValueOnce(preview).mockReturnValueOnce(host)

    await importLauncher()
    build.emit('exit', 0)
    preview.emit('exit', 1)

    expect(host.kill).toHaveBeenCalled()
    vi.advanceTimersByTime(3000)
    expect(exitSpy).toHaveBeenCalledWith(1)
  })
})
