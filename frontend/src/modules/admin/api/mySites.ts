import type {
  MySiteMapping,
  MySiteMappingOptionsResponse,
  MySiteStatus,
  PendingConnectionKey,
  RealBindRequest,
  RealConnectRequest,
  RealConnectResponse,
  RealConnection,
  RealDisconnectRequest,
  UpdateRealConnectionGroupsRequest,
  UpstreamKeyItem,
} from '../types/mySites'
import {
  authUnauthorizedErrorKey,
  getAccessToken,
  handleAuthExpired,
  isUnauthorizedApiResponse,
} from '@/modules/auth/api/auth'

const apiBaseUrl = import.meta.env.VITE_API_BASE_URL ?? '/api'

const endpoint = (path: string): string => `${apiBaseUrl.replace(/\/$/, '')}${path}`

const authHeaders = (): HeadersInit => {
  const token = getAccessToken()
  if (!token) return {}
  return { Authorization: `Bearer ${token}` }
}

type AdminErrorPayload = {
  message?: string
  pendingKey?: PendingConnectionKey
}

export class PendingConnectionKeyError extends Error {
  constructor(message: string, readonly pendingKey: PendingConnectionKey) {
    super(message)
  }
}

const requestJson = async <T>(path: string, options: RequestInit = {}): Promise<T> => {
  let response: Response
  try {
    response = await fetch(endpoint(path), {
      ...options,
      headers: {
        Accept: 'application/json',
        'Content-Type': 'application/json',
        ...authHeaders(),
        ...(options.headers ?? {}),
      },
    })
  } catch (error) {
    throw new Error('admin.mySites.errors.network')
  }

  const text = await response.text()
  const payload = text ? JSON.parse(text) as T & AdminErrorPayload : ({} as T & AdminErrorPayload)

  if (!response.ok) {
    if (isUnauthorizedApiResponse(response.status, payload)) {
      handleAuthExpired()
      throw new Error(authUnauthorizedErrorKey)
    }

    if (payload.pendingKey && payload.message) {
      throw new PendingConnectionKeyError(payload.message, payload.pendingKey)
    }
    throw new Error(payload.message ?? 'admin.mySites.errors.request')
  }

  return payload
}

export const getMySiteMappingOptions = async (): Promise<MySiteMappingOptionsResponse> => requestJson<MySiteMappingOptionsResponse>('/my-sites/mapping-options')

export const saveMySiteMappings = async (mappings: MySiteMapping[]): Promise<MySiteStatus> => (
  requestJson<MySiteStatus>('/my-sites/mappings', {
    method: 'PUT',
    body: JSON.stringify({ mappings }),
  })
)

export const realConnect = async (req: RealConnectRequest): Promise<RealConnectResponse> => (
  requestJson<RealConnectResponse>('/my-sites/real-connect', {
    method: 'POST',
    body: JSON.stringify(req),
  })
)

export const listRealConnections = async (): Promise<RealConnection[]> =>
  requestJson<RealConnection[]>('/my-sites/real-connections')

export const updateRealConnectionGroups = async (connectionId: string, request: UpdateRealConnectionGroupsRequest): Promise<RealConnection> => {
  const response = await requestJson<{ connection: RealConnection }>(`/my-sites/real-connections/${encodeURIComponent(connectionId)}/groups`, {
    method: 'PATCH',
    body: JSON.stringify({ ...request, connectionId }),
  })
  return response.connection
}

export const listUpstreamKeys = async (siteId: string): Promise<UpstreamKeyItem[]> =>
  requestJson<UpstreamKeyItem[]>(`/my-sites/upstream-keys?siteId=${encodeURIComponent(siteId)}`)

export const realBind = async (req: RealBindRequest): Promise<RealConnectResponse> => (
  requestJson<RealConnectResponse>('/my-sites/real-bind', {
    method: 'POST',
    body: JSON.stringify(req),
  })
)

export const realDisconnect = async (req: RealDisconnectRequest): Promise<void> => {
  await requestJson<{ ok: boolean }>('/my-sites/real-disconnect', {
    method: 'POST',
    body: JSON.stringify(req),
  })
}

export const repairRealConnectionAccount = async (connectionId: string): Promise<void> => {
  await requestJson(`/my-sites/real-connections/${encodeURIComponent(connectionId)}/repair`, { method: 'POST' })
}

export const listBindingModels = (query: { siteId: string; groupId: string; connectionId?: string; keyId?: string }, signal?: AbortSignal): Promise<{items: string[]; source: string; warning?: string}> => {
 const params = new URLSearchParams({siteId: query.siteId, groupId: query.groupId})
 if (query.connectionId) params.set('connectionId',query.connectionId)
 if (query.keyId) params.set('keyId',query.keyId)
 return requestJson(`/my-sites/binding-models?${params}`, { signal })
}

export interface ModelAllowlist {
  enabled: boolean
  models: string[]
}

export interface ForwardingModelSettings extends ModelAllowlist {
  mediaModels?: string[]
}

export interface ForwardingModelSync extends ForwardingModelSettings {
  added: number
  upstreamCount: number
  mediaNeedsProtocol: number
}

export interface OwnGroupSettings {
  status: 'active' | 'inactive'
  allowlist?: ModelAllowlist
  candidates?: string[]
}

export const getForwardingModelSettings = (connectionId: string, signal?: AbortSignal): Promise<ForwardingModelSettings> =>
  requestJson(`/my-sites/real-connections/${encodeURIComponent(connectionId)}/model-allowlist`, { signal })

export const updateForwardingModelSettings = (connectionId: string, data: ModelAllowlist): Promise<ForwardingModelSettings> =>
  requestJson(`/my-sites/real-connections/${encodeURIComponent(connectionId)}/model-allowlist`, {
    method: 'PUT',
    body: JSON.stringify(data),
  })

export const syncForwardingModels = (connectionId: string): Promise<ForwardingModelSync> =>
  requestJson(`/my-sites/real-connections/${encodeURIComponent(connectionId)}/model-allowlist/sync`, { method: 'POST' })

export const getOwnGroupSettings = (groupId: string): Promise<OwnGroupSettings> =>
  requestJson(`/my-sites/own-groups/${encodeURIComponent(groupId)}`)

export const updateOwnGroupSettings = (groupId: string, data: Pick<Partial<OwnGroupSettings>, 'status' | 'allowlist'>): Promise<OwnGroupSettings> =>
  requestJson(`/my-sites/own-groups/${encodeURIComponent(groupId)}`, {
    method: 'PATCH',
    body: JSON.stringify(data),
  })
