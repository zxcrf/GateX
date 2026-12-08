/** What kind of failure a sync error is, to say what to do about it (higress.failure.<kind>). */
export type FailureKind = 'exists' | 'removed' | 'grant' | 'group' | 'noEmail' | 'other'

export function failureKind(error: string): FailureKind {
  if (/no email/i.test(error)) return 'noEmail'
  if (/removed member/i.test(error)) return 'removed'
  if (/^grant model/i.test(error)) return 'grant'
  if (/already exists|API_KEY_EXISTS/i.test(error)) return 'exists'
  if (/GROUP_NOT_ALLOWED/.test(error)) return 'group'
  if (/group/i.test(error)) return 'group'
  return 'other'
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
