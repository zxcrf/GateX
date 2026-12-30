#!/usr/bin/env node
// Prints the Go packages whose tests are affected by the current diff (`BASE_REF...HEAD` plus
// workspace, staged and untracked files), for a fast targeted `go test` loop.
// Zero dependencies. Usage: node scripts/gatex/affected-go-pkgs.mjs [--base <ref>] [--files p1,p2] [--self-test]
import { execFileSync } from 'node:child_process'
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const backend = resolve(root, 'backend')

// Any of these change what most packages compile or assert, so scoping stops paying off.
const HIGH_FANOUT = [
  /^backend\/go\.(mod|sum)$/,
  /^backend\/Makefile$/,
  /^backend\/\.golangci\.yml$/,
  /^backend\/migrations\//,
  /^backend\/ent\//,
  /^backend\/internal\/domain\//,
  /^backend\/[^/]+$/, // any other file at the backend root (module-level config)
]

function git(args) {
  return execFileSync('git', args, { cwd: root, encoding: 'utf8' })
}

function changedFiles(base) {
  const parts = [
    git(['diff', '--name-only', `${base}...HEAD`]),
    git(['diff', '--name-only']),
    git(['diff', '--cached', '--name-only']),
    git(['ls-files', '--others', '--exclude-standard']),
  ]
  return [...new Set(parts.join('\n').split('\n').filter(Boolean))]
}

function hasGoFiles(dir) {
  try {
    return readdirSync(resolve(root, dir), { withFileTypes: true }).some((e) => e.isFile() && e.name.endsWith('.go'))
  } catch {
    return false
  }
}

// Maps one changed path to the package directory that owns it, or null when it cannot be attributed.
function packageOf(file, goFilesIn) {
  if (file.endsWith('.go')) {
    const dir = dirname(file)
    return dir === 'backend' ? './' : `./${dir.slice('backend/'.length)}`
  }
  // Non-Go files (testdata, fixtures, embeds) belong to the nearest ancestor that is a Go package.
  for (let dir = dirname(file); dir !== 'backend' && dir !== '.'; dir = dirname(dir)) {
    if (goFilesIn(dir)) return `./${dir.slice('backend/'.length)}`
  }
  return null
}

export function affected({ files, graph, goFilesIn = hasGoFiles }) {
  const backendFiles = files.filter((f) => f.startsWith('backend/'))
  if (!backendFiles.length) return { pkgs: [] }

  const fanout = backendFiles.find((f) => HIGH_FANOUT.some((re) => re.test(f)))
  if (fanout) return { fallback: `high-fanout file changed: ${fanout}` }

  const roots = new Set()
  for (const file of backendFiles) {
    const pkg = packageOf(file, goFilesIn)
    if (!pkg) return { fallback: `cannot map ${file} to a Go package` }
    roots.add(pkg)
  }

  const missing = [...roots].filter((r) => !graph.has(r)).sort()
  if (missing.length) return { fallback: `changed package not in go list output: ${missing.join(' ')}` }

  const pkgs = closure(graph, [...roots])
  if (pkgs.length > graph.size * 0.6) return { fallback: `affected ${pkgs.length}/${graph.size} packages (>60%)` }
  return { pkgs }
}

// Reverse dependency closure: every package that (transitively) imports or test-imports a root.
export function closure(graph, roots) {
  const hit = new Set(roots.filter((r) => graph.has(r)))
  for (let grew = true; grew; ) {
    grew = false
    for (const [pkg, deps] of graph) {
      if (hit.has(pkg)) continue
      for (const dep of deps) {
        if (hit.has(dep)) {
          hit.add(pkg)
          grew = true
          break
        }
      }
    }
  }
  return [...hit].sort()
}

const modulePath = /^module\s+(\S+)/m.exec(readFileSync(resolve(backend, 'go.mod'), 'utf8'))?.[1]

function parseGraph(stdout) {
  const rel = (p) => (p === modulePath ? './' : p.startsWith(`${modulePath}/`) ? `./${p.slice(modulePath.length + 1)}` : p)
  const graph = new Map()
  for (const line of stdout.split('\n')) {
    if (!line.trim()) continue
    const [imp, deps = '', testImports = '', xtestImports = ''] = line.split('|')
    const imported = [...deps.split(/\s+/), ...testImports.split(/\s+/), ...xtestImports.split(/\s+/)].filter(Boolean)
    graph.set(rel(imp), new Set(imported.map(rel)))
  }
  return graph
}

function goGraph() {
  const format = '{{.ImportPath}}|{{join .Deps " "}}|{{join .TestImports " "}}|{{join .XTestImports " "}}'
  const stdout = execFileSync('go', ['list', '-f', format, './...'], { cwd: backend, encoding: 'utf8', maxBuffer: 256 * 1024 * 1024 })
  return parseGraph(stdout)
}

const SELF_GRAPH = new Map([
  ['./internal/a', new Set()],
  ['./internal/b', new Set(['./internal/a'])],
  ['./internal/c', new Set(['./internal/b'])],
  ['./internal/other', new Set(['github.com/x/y'])],
  ...['d', 'e', 'f', 'g', 'h'].map((name) => [`./internal/${name}`, new Set(['github.com/x/y'])]),
])
// Self-test packages live under backend/, so the fake fs probe strips that prefix.
const depsOf = (graph) => (dir) => graph.has(`./${dir.slice('backend/'.length)}`)

function selfTest() {
  const cases = [
    ['direct change', ['backend/internal/a/a.go'], SELF_GRAPH, ['./internal/a', './internal/b', './internal/c']],
    ['testdata maps to owning package', ['backend/internal/a/testdata/fix.json'], SELF_GRAPH, ['./internal/a', './internal/b', './internal/c']],
    ['unrelated package', ['backend/internal/other/o.go'], SELF_GRAPH, ['./internal/other']],
    ['frontend only', ['frontend/src/App.vue'], SELF_GRAPH, []],
    ['high fanout', ['backend/go.mod'], SELF_GRAPH, './...'],
    ['backend root config', ['backend/.golangci.yml'], SELF_GRAPH, './...'],
    ['unmappable file', ['backend/LICENSE'], SELF_GRAPH, './...'],
  ]
  let bad = 0
  for (const [name, files, graph, want] of cases) {
    const got = affected({ files, graph, goFilesIn: depsOf(graph) })
    const value = got.fallback ? './...' : got.pkgs
    const ok = JSON.stringify(value) === JSON.stringify(want) && (want !== './...' || Boolean(got.fallback))
    console.log(`  ${ok ? 'ok  ' : 'FAIL'} ${name}: ${got.fallback ?? JSON.stringify(value)}`)
    if (!ok) bad++
  }
  // 4 of 5 packages affected because everything imports a: over the 60% budget, so fall back.
  const wide = new Map([['./a', new Set()], ['./b', new Set(['./a'])], ['./c', new Set(['./a'])], ['./d', new Set(['./a'])], ['./e', new Set(['github.com/x/y'])]])
  const wideGot = affected({ files: ['backend/a/a.go'], graph: wide, goFilesIn: depsOf(wide) })
  console.log(`  ${wideGot.fallback ? 'ok  ' : 'FAIL'} over-60% fallback: ${wideGot.fallback}`)
  if (!wideGot.fallback) bad++
  if (bad) {
    console.error(`affected-go-pkgs --self-test: ${bad} problem(s)`)
    process.exit(1)
  }
  console.log('affected-go-pkgs --self-test: ok')
}

const args = process.argv.slice(2)
const option = (name) => {
  const at = args.indexOf(name)
  return at >= 0 ? args[at + 1] : undefined
}

if (args.includes('--self-test')) {
  selfTest()
} else {
  const fallback = (reason) => {
    console.error(`affected-go-pkgs: ${reason}; falling back to ./...`)
    console.log('./...')
  }
  const files = option('--files')?.split(',').filter(Boolean)
  let changed
  try {
    changed = files ?? changedFiles(option('--base') ?? 'origin/main')
  } catch (e) {
    fallback(`git diff failed (${e.message.trim()})`)
    process.exit(0)
  }
  let result
  try {
    result = affected({ files: changed, graph: goGraph() })
  } catch (e) {
    fallback(`go list failed (${e.message.trim()})`)
    process.exit(0)
  }
  if (result.fallback) fallback(result.fallback)
  else console.log(result.pkgs.join(' '))
}
