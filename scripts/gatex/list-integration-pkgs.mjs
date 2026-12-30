#!/usr/bin/env node
// Lists backend packages whose tests need the `integration` build tag, so CI can run them without
// re-running the ~1000 untagged tests that `go test -tags=integration ./...` also compiles.
// Zero dependencies. Usage: node scripts/gatex/list-integration-pkgs.mjs [--filter-pkgs p1,p2] [--self-test]
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const backend = resolve(root, 'backend')

// Build constraints only count before the package clause, and the tag must not be negated.
// Repeated `// +build` lines are ANDed, so a negated one anywhere excludes the package.
export function hasIntegrationTag(text) {
  let positive = false
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (/^package[\s]/.test(line)) break
    const expr = /^\/\/go:build\s+(.+)$/.exec(line)?.[1] ?? /^\/\/\s*\+build\s+(.+)$/.exec(line)?.[1]
    if (!expr) continue
    if (/!\s*integration\b/.test(expr)) return false
    if (/(^|[^A-Za-z0-9_])integration([^A-Za-z0-9_]|$)/.test(expr)) positive = true
  }
  return positive
}

function walk(dir) {
  const files = []
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    if (ent.name === 'testdata' || ent.name === 'node_modules' || ent.name.startsWith('.')) continue
    const full = join(dir, ent.name)
    if (ent.isDirectory()) files.push(...walk(full))
    else if (ent.name.endsWith('_test.go')) files.push(full)
  }
  return files
}

export function scan() {
  const pkgs = new Set()
  for (const file of walk(backend)) {
    if (!hasIntegrationTag(readFileSync(file, 'utf8'))) continue
    const rel = relative(backend, dirname(file)).split(sep).join('/')
    pkgs.add(rel ? `./${rel}` : './')
  }
  return [...pkgs].sort()
}

const normalize = (p) => (p.startsWith('./') ? p : `./${p}`).replace(/\/+$/, '') || './'

function selfTest() {
  const cases = [
    ['//go:build integration\n\npackage x\n', true],
    ['//go:build unit || integration\n\npackage x\n', true],
    ['// +build integration\n\npackage x\n', true],
    ['// +build unit\n// +build integration\n\npackage x\n', true],
    ['//go:build !integration\n\npackage x\n', false],
    ['//go:build unit && !integration\n\npackage x\n', false],
    ['//go:build integration && linux\n\npackage x\n', true],
    ['//go:build integrationfoo\n\npackage x\n', false],
    ['// Copyright\n\npackage x\n\n//go:build integration\n', false],
    ['package x\n\n// +build integration\n', false],
  ]
  let bad = 0
  for (const [text, want] of cases) {
    const got = hasIntegrationTag(text)
    console.log(`  ${got === want ? 'ok  ' : 'FAIL'} ${JSON.stringify(text.split('\n')[0])} -> ${got}`)
    if (got !== want) bad++
  }
  const pkgs = scan()
  console.log(`  ${pkgs.length ? 'ok  ' : 'FAIL'} scanned ${pkgs.length} integration packages`)
  if (!pkgs.length) bad++
  for (const p of pkgs.filter((p) => !p.startsWith('./'))) {
    console.log(`  FAIL package path ${p} is not relative`)
    bad++
  }
  if (bad) {
    console.error(`list-integration-pkgs --self-test: ${bad} problem(s)`)
    process.exit(1)
  }
  console.log('list-integration-pkgs --self-test: ok')
}

const args = process.argv.slice(2)
if (args.includes('--self-test')) {
  selfTest()
} else {
  const at = args.indexOf('--filter-pkgs')
  const filter = at >= 0 ? args[at + 1] : undefined
  let pkgs = scan()
  if (filter !== undefined) {
    const wanted = new Set(filter.split(/[,\s]+/).filter(Boolean).map(normalize))
    pkgs = wanted.has('./...') ? pkgs : pkgs.filter((p) => wanted.has(normalize(p)))
  }
  console.log(pkgs.join(' '))
}
