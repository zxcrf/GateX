/**
 * AIStack 的 GPUStack 就绪部署 (backend/internal/gatex/httpapi/handlers_aistack.go): read through GateX, which calls
 * AIStack with a ticket for the signed-in platform administrator. 503 GATEX_AISTACK_NOT_CONFIGURED when this
 * server has no gatex.aistack.base_url or no gatex.sso. A provider is created from a deployment with
 * CreateProviderBody.aistack: the address and key are read on the server.
 */
import { http } from './http'

export interface AIStackConnection {
  id: string
  name: string
  enabled: boolean
}

export interface AIStackDeployment {
  connection_id: string
  model_id: number
  name: string
  /** The model name GPUStack's gateway is called with. */
  call_name: string
  backend?: string
  replicas: number
  ready_replicas: number
}

export interface AIStackDeploymentPage {
  items: AIStackDeployment[]
  page: number
  page_size: number
  total: number
  has_more?: boolean
}

export async function listAIStackConnections(signal?: AbortSignal): Promise<AIStackConnection[]> {
  return (await http.get<{ items: AIStackConnection[] }>('/gatex/admin/aistack/gpustack/connections', { signal })).data.items
}

export async function listAIStackDeployments(connectionId: string, search = '', signal?: AbortSignal): Promise<AIStackDeploymentPage> {
  const params: Record<string, string | number> = { connection_id: connectionId, page_size: 100 }
  if (search.trim()) params.search = search.trim()
  return (await http.get<AIStackDeploymentPage>('/gatex/admin/aistack/gpustack/deployments', { params, signal })).data
}
