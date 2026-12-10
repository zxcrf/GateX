import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const viteBin = fileURLToPath(new URL('../node_modules/vite/bin/vite.js', import.meta.url))
const children = []
let stopping = false

function shutdown(code) {
  if (stopping) return
  stopping = true
  for (const child of children) {
    if (!child.killed) child.kill('SIGTERM')
  }
  setTimeout(() => process.exit(code), 3000).unref()
}

function spawnChild(args) {
  const child = spawn(process.execPath, [viteBin, ...args], { stdio: 'inherit', env: process.env })
  children.push(child)
  return child
}

// Long-running services only: an unexpected exit tears the whole stack down.
function startService(args) {
  const child = spawnChild(args)
  child.on('exit', (code) => {
    if (child.killed) return
    shutdown(code ?? 1)
  })
  return child
}

// Build is a one-shot step: exit 0 just starts preview + host; only a failure stops everything.
const build = spawnChild(['build', '--config', 'vite.gatex-micro.config.ts'])
build.on('exit', (code) => {
  if (code !== 0) {
    shutdown(code ?? 1)
    return
  }
  // Port/strictPort come from vite.gatex-micro.config.ts (VITE_GATEX_MICRO_PREVIEW_PORT).
  startService(['preview', '--config', 'vite.gatex-micro.config.ts'])
  startService(['--config', 'vite.config.ts'])
})

process.on('SIGINT', () => shutdown(0))
process.on('SIGTERM', () => shutdown(0))
