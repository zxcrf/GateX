/** What kind of failure a sync error is, to say what to do about it (higress.failure.<kind>). */
export type FailureKind = 'exists' | 'removed' | 'grant' | 'scope' | 'group' | 'noEmail' | 'other'

export function failureKind(error: string): FailureKind {
  if (/no email/i.test(error)) return 'noEmail'
  if (/removed member/i.test(error)) return 'removed'
  if (/^grant model/i.test(error)) return 'grant'
  // The key was created, its model scope (#58) was not written.
  if (/^model scope/i.test(error)) return 'scope'
  if (/already exists|API_KEY_EXISTS/i.test(error)) return 'exists'
  if (/GROUP_NOT_ALLOWED/.test(error)) return 'group'
  if (/group/i.test(error)) return 'group'
  return 'other'
}

/**
 * A synced key's warning (higressimport outcome.warn: parts joined by "; "), each part as a message key and its
 * models: a model no grant was made for (open to everybody, or not in the catalogue), models left out of the key's
 * model scope (not callable here), or a key left unlimited (none of its models callable here). Anything else is shown
 * as it is (`key` empty).
 */
export interface WarningPart {
  key: '' | 'warning' | 'scopeDropped' | 'scopeUnlimited'
  models: string
  raw: string
}

export function warningParts(warning: string): WarningPart[] {
  const parts = warning.split('; ').map((s) => s.trim()).filter(Boolean)
  return parts.map((raw) => {
    let m = /^no grant made for: (.*)$/.exec(raw)
    if (m) return { key: 'warning', models: m[1], raw }
    m = /^not callable here, left out of its models: (.*)$/.exec(raw)
    if (m) return { key: 'scopeDropped', models: m[1], raw }
    if (/^not limited to its models/.test(raw)) return { key: 'scopeUnlimited', models: '', raw }
    return { key: '', models: '', raw }
  })
}

/** "a=b" lines ↔ the model map. A line without "=" is an error (its 1-based number is returned). */
export function parseModelMap(text: string): { map: Record<string, string>; badLine: number } {
  const map: Record<string, string> = {}
  const lines = text.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line) continue
    const at = line.indexOf('=')
    const from = at < 0 ? '' : line.slice(0, at).trim()
    if (!from) return { map, badLine: i + 1 }
    map[from.toLowerCase()] = line.slice(at + 1).trim()
  }
  return { map, badLine: 0 }
}

export const formatModelMap = (map: Record<string, string>): string =>
  Object.keys(map)
    .sort()
    .map((k) => `${k}=${map[k]}`)
    .join('\n')
