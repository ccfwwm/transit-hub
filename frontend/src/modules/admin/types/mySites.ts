export interface MySiteGroupRef {
  siteId: string
  groupName: string
}

export type AutoPricingSource = 'primary_upstream' | 'lowest_upstream' | 'highest_upstream' | 'average_upstream'
export type AutoPricingStrategy = 'fixed' | 'percentage'

export interface MySiteMapping {
  ownGroup: string
  upstreamTargets: MySiteGroupRef[]
  enableAutoPricing?: boolean
  autoPricingSource?: AutoPricingSource
  primaryUpstreamSiteId?: string
  primaryUpstreamGroupName?: string
  autoPricingStrategy?: AutoPricingStrategy
  fixedIncrease?: number
  percentageIncrease?: number
  adjustThresholdPercent?: number
  minMultiplier?: number | null
  maxMultiplier?: number | null
  enableAutoPricingNotify?: boolean
  autoPricingNotifyBotIds?: string[]
  autoPricingNotifyTemplate?: string
}

export interface MySiteStatus {
  authenticated: boolean
  baseUrl?: string
  email?: string
  mappings?: MySiteMapping[]
}

export interface MySiteMappingOptionsResponse {
  platform: 'sub2api' | 'newapi'
  ownGroups: MySiteMappingOwnGroupOption[]
  mappings: MySiteMapping[]
}

export interface MySiteMappingOwnGroupOption {
  id: string
  siteName: string
  groupName: string
  multiplier: number
  platform: string
  status: string
  isExclusive: boolean
  subscriptionType: string
}

export interface RealConnectRequest {
  allowWhenUpstreamRateGteOwn?: boolean
  testModelId?: string
  upstreamSiteId: string
  upstreamGroupId: string
  upstreamGroupName: string
  groupType: string
  channelType?: number
  ownGroupIds: string[]
  pendingKey?: { ownGroupId: string; tokenId: string; key: string }
}

export interface PendingConnectionKey {
  ownGroupId: string
  tokenId: string
  tokenName: string
  apiUrl?: string
  reason?: string
  httpStatus?: number
}

export interface NewAPIChannelType {
  id: number
  name: string
}

export const NEW_API_CHANNEL_TYPES: NewAPIChannelType[] = [
  { id: 1, name: 'OpenAI' },
  { id: 2, name: 'Midjourney' },
  { id: 3, name: 'Azure' },
  { id: 4, name: 'Ollama' },
  { id: 5, name: 'MidjourneyPlus' },
  { id: 6, name: 'OpenAIMax' },
  { id: 7, name: 'OhMyGPT' },
  { id: 8, name: 'Custom' },
  { id: 9, name: 'AILS' },
  { id: 10, name: 'AIProxy' },
  { id: 11, name: 'PaLM' },
  { id: 12, name: 'API2GPT' },
  { id: 13, name: 'AIGC2D' },
  { id: 14, name: 'Anthropic' },
  { id: 15, name: 'Baidu' },
  { id: 16, name: 'Zhipu' },
  { id: 17, name: 'Ali' },
  { id: 18, name: 'Xunfei' },
  { id: 19, name: '360' },
  { id: 20, name: 'OpenRouter' },
  { id: 21, name: 'AIProxyLibrary' },
  { id: 22, name: 'FastGPT' },
  { id: 23, name: 'Tencent' },
  { id: 24, name: 'Gemini' },
  { id: 25, name: 'Moonshot' },
  { id: 26, name: 'ZhipuV4' },
  { id: 27, name: 'Perplexity' },
  { id: 31, name: 'LingYiWanWu' },
  { id: 33, name: 'AWS' },
  { id: 34, name: 'Cohere' },
  { id: 35, name: 'MiniMax' },
  { id: 36, name: 'SunoAPI' },
  { id: 37, name: 'Dify' },
  { id: 38, name: 'Jina' },
  { id: 39, name: 'Cloudflare' },
  { id: 40, name: 'SiliconFlow' },
  { id: 41, name: 'VertexAI' },
  { id: 42, name: 'Mistral' },
  { id: 43, name: 'DeepSeek' },
  { id: 44, name: 'MokaAI' },
  { id: 45, name: 'VolcEngine' },
  { id: 46, name: 'BaiduV2' },
  { id: 47, name: 'Xinference' },
  { id: 48, name: 'xAI' },
  { id: 49, name: 'Coze' },
  { id: 50, name: 'Kling' },
  { id: 51, name: 'Jimeng' },
  { id: 52, name: 'Vidu' },
  { id: 53, name: 'Submodel' },
  { id: 54, name: 'DoubaoVideo' },
  { id: 55, name: 'Sora' },
  { id: 56, name: 'Replicate' },
  { id: 57, name: 'Codex' },
  { id: 58, name: 'Advanced Custom' },
  { id: 59, name: 'Sub2API' },
  { id: 60, name: 'New API' },
  { id: 61, name: 'Task Plugin' },
]

export interface RealConnection {
  allowWhenUpstreamRateGteOwn?: boolean
  testModelId?: string
	upstreamApiUrl?: string
  id: string
  upstreamSiteId: string
  upstreamGroupId: string
  upstreamGroupName: string
  upstreamKeyId: string
  adminAccountId: string
  adminAccountName: string
  ownGroupIds: string[]
  groupType: string
  createdAt: string
}

export interface RealBindRequest {
  pendingKey?: RealConnectRequest['pendingKey']
  confirmKeyGroup?: boolean
  allowWhenUpstreamRateGteOwn?: boolean
  testModelId?: string
  upstreamSiteId: string
  upstreamGroupId: string
  upstreamGroupName: string
  upstreamKeyId: string
  ownGroupIds: string[]
  groupType: string
}

export interface UpstreamKeyItem {
  unavailable?: string
  confirmGroup?: boolean
  id: string
  name: string
  groupId: string
  groupName: string
  status: string
}

export interface RealConnectResponse {
  connection: RealConnection
  connections?: RealConnection[]
}

export interface RealDisconnectRequest {
  connectionId: string
  mode: 'unlink' | 'full'
}

export interface UpdateRealConnectionGroupsRequest {
  reuseAccount?: boolean
  allowWhenUpstreamRateGteOwn?: boolean
  testModelId?: string
  connectionId: string
  ownGroupIds: string[]
}
