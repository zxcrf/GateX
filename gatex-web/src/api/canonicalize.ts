/**
 * 对话重排（Chat Completions tools / tool_calls 参数 JSON 键序规范化）开关：
 * - GET /gatex/admin/canonicalize-tool-args
 * - PUT /gatex/admin/canonicalize-tool-args
 */
import { http } from './http'

export type CanonicalizeMode = 'off' | 'allowlist' | 'all'

export interface CanonicalizeSettings {
  mode: CanonicalizeMode
  api_key_ids: number[]
}

export async function getCanonicalizeSettings(signal?: AbortSignal): Promise<CanonicalizeSettings> {
  return (await http.get<CanonicalizeSettings>('/gatex/admin/canonicalize-tool-args', { signal })).data
}

export async function updateCanonicalizeSettings(payload: CanonicalizeSettings): Promise<CanonicalizeSettings> {
  return (await http.put<CanonicalizeSettings>('/gatex/admin/canonicalize-tool-args', payload)).data
}
