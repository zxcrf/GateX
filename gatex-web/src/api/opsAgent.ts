/** GateX ops agent options (`GET /gatex/ops-agent/api/options`, backend/internal/gatex/opsagent/options.go). */
import axios from 'axios'
import { http } from './http'

export interface OpsAgentModelOption {
  code: string
  display_name: string
  vendor: string
  platform: string
  context_window: number
  available: boolean
  description: string
}

export interface OpsAgentKeyOption {
  id: number
  name: string
  masked_key: string
  group_id: number | null
  group_name: string
}

export interface OpsAgentOptionsResponse {
  enabled: boolean
  models: OpsAgentModelOption[]
  keys: OpsAgentKeyOption[]
  default_model: string
  default_key_id: number | null
  selected_key_id: number | null
}

export type OpsAgentOptionsResult =
  | { kind: 'ok'; data: OpsAgentOptionsResponse }
  | { kind: 'disabled'; message: string }

/** Load the aggregated model/key options; a disabled service (503) is a normal state, not an error. */
export async function loadOpsAgentOptions(apiKeyId?: number | null): Promise<OpsAgentOptionsResult> {
  try {
    const params = apiKeyId && apiKeyId > 0 ? { api_key_id: apiKeyId } : undefined
    const { data } = await http.get<OpsAgentOptionsResponse>('/gatex/ops-agent/api/options', {
      params,
      rawResponse: true
    })
    return { kind: 'ok', data }
  } catch (err) {
    if (axios.isAxiosError(err) && err.response?.status === 503) {
      const body = err.response.data as { status?: string; message?: string } | undefined
      if (body?.status === 'disabled' || body?.status === undefined) {
        return { kind: 'disabled', message: body?.message ?? '' }
      }
    }
    throw err
  }
}
