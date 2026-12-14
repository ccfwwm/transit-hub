export type ChannelMonitorStatus =
  | 'unknown'
  | 'healthy'
  | 'failed'
  | 'auto_paused'
  | 'balance_paused'
  | 'manual_paused'
  | 'unsupported'
  | 'generating'
  | 'config_error'

export interface ChannelMonitorStats {
  total: number
  available: number
  failed: number
  balancePaused: number
  manualPaused: number
  monitorPaused: number
  dispatchPaused: number
  unsupported: number
}

export interface ChannelMonitorGroup {
  oauthCount?: number
  groupId: string
  groupName: string
  platform: string
  total: number
  available: number
  failed: number
  balancePaused: number
  manualPaused: number
  monitorPaused: number
  dispatchPaused: number
  lastCheckedAt: string | null
}

export interface ChannelMonitorChannel {
  keyWhitelistEnabled?:boolean
  modelSummary?: {id:string;model:string;status:string;source:string;scope?:string;fresh?:boolean;checkedAt?:string|null;message?:string;timeline?:{status:string;checkedAt?:string|null;latencyMs?:number|null}[]}
  keyPolicy?: {allowedIPs:string[];version:number;inherited:boolean;observedIPs:string[];observedAt?:string;boundKeys:number}
  dispatchState?: string
  ruleId: string
  connectionId: string
  enabled: boolean
  supported: boolean
  repairAvailable: boolean
  checkSupported: boolean
  dispatchUnavailableReason: string
  manualPaused: boolean
  activeCheckEnabled?: boolean
  schedulable: boolean | null
  schedulableManaged: boolean
  schedulableConflict: boolean
  autoEnableBlocked: boolean
  priorityManaged: boolean
  priorityConflict: boolean
  takeoverAvailable: boolean
  status: ChannelMonitorStatus
  siteId: string
  siteName: string
  sitePlatform: string
  upstreamGroupId: string
  upstreamGroupName: string
  groupType: string
  adminAccountId: string
  adminAccountName: string
  ownGroups: string[]
  ownGroupIds: string[]
  detectionGroupId: string
  effectiveTestMode: string
  mediaTaskKey?: string
  groupStates: Array<{models?: Array<{model:string,mode:string,status:string,message:string,source?:string}>, groupId: string, status: ChannelMonitorStatus, model: string, mode: string, consecutiveFailures: number, message: string}>
  balance: number | null
  accountRateMultiplier: number | null
  accountPriority: number | null
  upstreamMultiplier: number | null
  upstreamEffectiveMultiplier: number | null
  upstreamMultiplierOverride: number | null
  allowWhenUpstreamRateGteOwn: boolean
  ownGroupMultiplier: number | null
  recommendedPriority: number | null
  rateGateStatus: RateGateStatus
  rateGateMessage: string
  checkIntervalMinutes: number
  failureThreshold: number
  balanceThreshold: number
  consecutiveFailures: number
  lastMessage: string
  lastLatencyMs: number | null
  lastCheckedAt: string | null
  nextCheckAt: string | null
  recentResults?: ChannelMonitorResult[] | null
  recentTotal: number
  recentSuccess: number
  uptimePercent: number
  testModelId: string
  effectiveTestModelId: string
  testModelSource: 'custom' | 'group' | 'global' | 'unsupported'
}

export interface ChannelMonitorSummary {
  oauthAccounts?: Array<{
    id: string
    groupIds: string[]
    priority: number | null
    schedulable: boolean | null
  }>
  snapshotVersion?: number
  updatedAt?: string
  stale?: boolean
  stats: ChannelMonitorStats
  groups: ChannelMonitorGroup[]
  channels: ChannelMonitorChannel[]
  rateRule: ChannelMonitorRateRuleView
  testModelConfig: ChannelMonitorTestModelConfig
}

export interface UpdateChannelMonitorRuleRequest {
  enabled?: boolean
  checkIntervalMinutes?: number
  failureThreshold?: number
  balanceThreshold?: number
  upstreamMultiplierOverride?: number | null
  testModelId?: string
  resetUpstreamMultiplierOverride?: boolean
  allowWhenUpstreamRateGteOwn?: boolean
}

export interface BulkUpdateChannelMonitorRuleRequest extends UpdateChannelMonitorRuleRequest {
  ruleIds: string[]
}

export interface ChannelMonitorResult {
  id: string
  ruleId: string
  connectionId: string
  status: ChannelMonitorStatus
  success: boolean
  message: string
  latencyMs: number | null
  model: string
  action: string
  startedAt: string
  finishedAt: string
  createdAt: string
}

export type RateGateStatus = 'allowed' | 'blocked' | 'missing' | 'skipped' | ''

export interface ChannelMonitorRateRule {
  enabled: boolean
  autoApplyOnCheck: boolean
  updatePriority: boolean
  stopWhenMissingRate: boolean
  lastAppliedAt: string | null
  updatedAt: string
}

export interface ChannelMonitorRateRuleView {
  planVersion?: string
  rule: ChannelMonitorRateRule
  summary: ChannelMonitorRateSummary
  rows: ChannelMonitorRateRow[]
  priorityGroups: ChannelMonitorPriorityGroupRule[]
  lastResult: ChannelMonitorRateApplyResult | null
}

export interface ChannelMonitorPriorityGroupRule {
  groupId: string
  groupName: string
  enabled: boolean
  autoApplyOnRateChange: boolean
  updatedAt: string
}

export interface ChannelMonitorRateSummary {
  total: number
  allowed: number
  blocked: number
  missing: number
  skipped: number
  wouldEnable: number
  wouldDisable: number
  priorityChanges: number
}

export interface ChannelMonitorRateDecision {
  groupName: string
  ownMultiplier: number | null
  allowed: boolean
  message: string
}

export interface ChannelMonitorRateRow {
  ruleId: string
  connectionId: string
  adminAccountId: string
  adminAccountName: string
  siteId: string
  siteName: string
  upstreamGroupName: string
  ownGroups: string[]
  groupDecisions: ChannelMonitorRateDecision[]
  accountRateMultiplier: number | null
  accountPriority: number | null
  upstreamMultiplier: number | null
  upstreamEffectiveMultiplier: number | null
  ownGroupMultiplier: number | null
  currentSchedulable: boolean | null
  suggestedSchedulable: boolean
  currentPriority: number | null
  suggestedPriority: number | null
  rateGateStatus: RateGateStatus
  rateGateMessage: string
  supported: boolean
}

export interface ChannelMonitorRateApplyResult {
  id: string
  action: string
  success: boolean
  message: string
  total: number
  enabledCount: number
  disabledCount: number
  priorityUpdated: number
  skippedCount: number
  rows: ChannelMonitorRateRow[]
  createdAt: string
}

export interface UpdateChannelMonitorRateRuleRequest {
  enabled?: boolean
  autoApplyOnCheck?: boolean
  updatePriority?: boolean
  stopWhenMissingRate?: boolean
}

export interface ChannelMonitorTestModelConfig {
  openaiModelId: string
  anthropicModelId: string
  grokModelId: string
  groupModels: ChannelMonitorGroupModelConfig[]
  balanceRefreshIntervalMinutes: number
  updatedAt: string
}

export interface ChannelMonitorGroupModelConfig {
  intervalMinutes?: number
  groupId: string
  groupName: string
  modelId: string
  mode?: 'text' | 'image' | 'video' | 'audio' | 'connection'
  prompt?: string
  size?: string
  seconds?: number
  adapter?: string
  presetModel?: string
}

export interface UpdateChannelMonitorTestModelConfigRequest {
  openaiModelId?: string
  anthropicModelId?: string
  grokModelId?: string
  groupModels?: ChannelMonitorGroupModelConfig[]
  balanceRefreshIntervalMinutes?: number
}
