package channel_monitor

import (
	"time"
	"transithub/backend/internal/modules/upstream"
)

const (
	DefaultCheckIntervalMinutes  = 2
	DefaultFailureThreshold      = 2
	DefaultBalanceThreshold      = 1.0
	DefaultOpenAITestModel       = "gpt-5.6-sol"
	DefaultAnthropicTestModel    = "claude-sonnet-5"
	DefaultGrokTestModel         = "grok-4.5"
	DefaultBalanceRefreshMinutes = 5
)

const (
	StatusUnknown       = "unknown"
	StatusHealthy       = "healthy"
	StatusFailed        = "failed"
	StatusAutoPaused    = "auto_paused"
	StatusBalancePaused = "balance_paused"
	StatusManualPaused  = "manual_paused"
	StatusUnsupported   = "unsupported"
	StatusGenerating    = "generating"
	StatusConfigError   = "config_error"
)

const (
	RateGateAllowed = "allowed"
	RateGateBlocked = "blocked"
	RateGateMissing = "missing"
	RateGateSkipped = "skipped"
)

type Rule struct {
	ID                   string  `json:"id"`
	UserID               string  `json:"-"`
	AdminAccountID       string  `json:"-"`
	ConnectionID         string  `json:"connectionId"`
	Enabled              bool    `json:"enabled"`
	CheckIntervalMinutes int     `json:"checkIntervalMinutes"`
	FailureThreshold     int     `json:"failureThreshold"`
	BalanceThreshold     float64 `json:"balanceThreshold"`
	// UpstreamMultiplierOverride allows correcting an upstream rate per channel.
	UpstreamMultiplierOverride  *float64   `json:"upstreamMultiplierOverride"`
	TestModelID                 string     `json:"testModelId,omitempty"`
	AllowWhenUpstreamRateGteOwn bool       `json:"allowWhenUpstreamRateGteOwn"`
	DesiredSchedulable          *bool      `json:"desiredSchedulable"`
	SchedulableManaged          bool       `json:"schedulableManaged"`
	OriginalSchedulable         *bool      `json:"originalSchedulable"`
	LastAppliedSchedulable      *bool      `json:"lastAppliedSchedulable"`
	SchedulableConflict         bool       `json:"schedulableConflict"`
	AutoEnableBlocked           bool       `json:"autoEnableBlocked"`
	PriorityManaged             bool       `json:"priorityManaged"`
	OriginalPriority            *int       `json:"originalPriority"`
	LastAppliedPriority         *int       `json:"lastAppliedPriority"`
	PriorityConflict            bool       `json:"priorityConflict"`
	ActiveCheckEnabled          bool       `json:"activeCheckEnabled"`
	ManualPaused                bool       `json:"manualPaused"`
	ConsecutiveFailures         int        `json:"consecutiveFailures"`
	LastStatus                  string     `json:"lastStatus"`
	LastMessage                 string     `json:"lastMessage"`
	LastLatencyMS               *int       `json:"lastLatencyMs"`
	LastCheckedAt               *time.Time `json:"lastCheckedAt"`
	NextCheckAt                 *time.Time `json:"nextCheckAt"`
	CreatedAt                   time.Time  `json:"createdAt"`
	UpdatedAt                   time.Time  `json:"updatedAt"`
	MonitorGroupID              string     `json:"-"`
}

type Result struct {
	ID           string    `json:"id"`
	RuleID       string    `json:"ruleId"`
	ConnectionID string    `json:"connectionId"`
	Status       string    `json:"status"`
	Success      bool      `json:"success"`
	Message      string    `json:"message"`
	LatencyMS    *int      `json:"latencyMs"`
	Model        string    `json:"model"`
	Action       string    `json:"action"`
	StartedAt    time.Time `json:"startedAt"`
	FinishedAt   time.Time `json:"finishedAt"`
	CreatedAt    time.Time `json:"createdAt"`
	GroupID      string    `json:"groupId,omitempty"`
	TaskID       string    `json:"taskId,omitempty"`
	GroupResults []Result  `json:"groupResults,omitempty"`
}

type AccountTestOptions struct {
	APIURL         string `json:"apiUrl,omitempty"`
	OneShot        bool   `json:"oneShot,omitempty"`
	Recover        bool   `json:"-"`
	IdempotencyKey string `json:"-"`
	ModelID        string
	Prompt         string
	Mode           string // text, image, video, or connection
	Size           string
	Seconds        int
	TaskID         string
	Adapter        string
	PresetModel    string
}

type AccountTestResult struct {
	Inconclusive bool
	Success      bool
	Message      string
	LatencyMS    int
	Model        string
	Pending      bool
	TaskID       string
	Uncertain    bool
	MediaTaskKey string
	Reused       bool
}

// MediaTask stores the single billable submission for an asynchronous media
// check. A task remains associated with its config fingerprint until it is
// completed or explicitly reset, so retries only poll the original task.
type MediaTask struct {
	Key               string             `json:"key"`
	UserID            string             `json:"-"`
	AdminAccountID    string             `json:"-"`
	RuleID            string             `json:"ruleId"`
	GroupID           string             `json:"groupId"`
	ModelID           string             `json:"modelId"`
	Mode              string             `json:"mode"`
	ConfigFingerprint string             `json:"configFingerprint"`
	TaskID            string             `json:"taskId"`
	Status            string             `json:"status"`
	Message           string             `json:"message"`
	CreatedAt         time.Time          `json:"createdAt"`
	UpdatedAt         time.Time          `json:"updatedAt"`
	Options           AccountTestOptions `json:"-"`
}

type AdminAccountStatus struct {
	Platform       string   `json:"-"`
	Type           string   `json:"-"`
	GroupIDs       []string `json:"-"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Schedulable    *bool    `json:"schedulable"`
	RateMultiplier *float64 `json:"rateMultiplier"`
	Priority       *int     `json:"priority"`
}

// OAuth accounts are managed by Sub2API. Only expose scheduling metadata.
type OAuthAccount struct {
	ID          string   `json:"id"`
	GroupIDs    []string `json:"groupIds"`
	Priority    *int     `json:"priority"`
	Schedulable *bool    `json:"schedulable"`
}

type SummaryResponse struct {
	OAuthAccounts   []OAuthAccount  `json:"oauthAccounts,omitempty"`
	SnapshotVersion int64           `json:"snapshotVersion"`
	UpdatedAt       *time.Time      `json:"updatedAt"`
	Stale           bool            `json:"stale"`
	Stats           SummaryStats    `json:"stats"`
	Groups          []GroupSummary  `json:"groups"`
	Channels        []ChannelStatus `json:"channels"`
	RateRule        RateRuleView    `json:"rateRule"`
	TestModelConfig TestModelConfig `json:"testModelConfig"`
}

type SummaryStats struct {
	Total          int `json:"total"`
	Available      int `json:"available"`
	Failed         int `json:"failed"`
	BalancePaused  int `json:"balancePaused"`
	ManualPaused   int `json:"manualPaused"`
	MonitorPaused  int `json:"monitorPaused"`
	DispatchPaused int `json:"dispatchPaused"`
	Unsupported    int `json:"unsupported"`
}

type GroupSummary struct {
	OAuthCount     int        `json:"oauthCount,omitempty"`
	GroupID        string     `json:"groupId"`
	GroupName      string     `json:"groupName"`
	Platform       string     `json:"platform"`
	Total          int        `json:"total"`
	Available      int        `json:"available"`
	Failed         int        `json:"failed"`
	BalancePaused  int        `json:"balancePaused"`
	ManualPaused   int        `json:"manualPaused"`
	MonitorPaused  int        `json:"monitorPaused"`
	DispatchPaused int        `json:"dispatchPaused"`
	LastCheckedAt  *time.Time `json:"lastCheckedAt"`
}

type ChannelStatus struct {
	KeyWhitelistEnabled         *bool                           `json:"keyWhitelistEnabled,omitempty"`
	ModelSummary                *upstream.ModelHealth           `json:"modelSummary,omitempty"`
	ModelSummaries              map[string]upstream.ModelHealth `json:"-"`
	KeyPolicy                   *upstream.GroupKeyPolicy        `json:"keyPolicy,omitempty"`
	DispatchState               string                          `json:"dispatchState"`
	RepairAvailable             bool                            `json:"repairAvailable"`
	CheckSupported              bool                            `json:"checkSupported"`
	DispatchUnavailableReason   string                          `json:"dispatchUnavailableReason"`
	RuleID                      string                          `json:"ruleId"`
	ConnectionID                string                          `json:"connectionId"`
	Enabled                     bool                            `json:"enabled"`
	Supported                   bool                            `json:"supported"`
	ActiveCheckEnabled          bool                            `json:"activeCheckEnabled"`
	ManualPaused                bool                            `json:"manualPaused"`
	Schedulable                 *bool                           `json:"schedulable"`
	SchedulableManaged          bool                            `json:"schedulableManaged"`
	SchedulableConflict         bool                            `json:"schedulableConflict"`
	AutoEnableBlocked           bool                            `json:"autoEnableBlocked"`
	PriorityManaged             bool                            `json:"priorityManaged"`
	PriorityConflict            bool                            `json:"priorityConflict"`
	TakeoverAvailable           bool                            `json:"takeoverAvailable"`
	Status                      string                          `json:"status"`
	SiteID                      string                          `json:"siteId"`
	SiteName                    string                          `json:"siteName"`
	SitePlatform                string                          `json:"sitePlatform"`
	UpstreamGroupID             string                          `json:"upstreamGroupId"`
	UpstreamGroupName           string                          `json:"upstreamGroupName"`
	GroupType                   string                          `json:"groupType"`
	AdminAccountID              string                          `json:"adminAccountId"`
	AdminAccountName            string                          `json:"adminAccountName"`
	OwnGroups                   []string                        `json:"ownGroups"`
	OwnGroupIDs                 []string                        `json:"ownGroupIds"`
	Balance                     *float64                        `json:"balance"`
	AccountRateMultiplier       *float64                        `json:"accountRateMultiplier"`
	AccountPriority             *int                            `json:"accountPriority"`
	UpstreamMultiplier          *float64                        `json:"upstreamMultiplier"`
	UpstreamEffectiveMultiplier *float64                        `json:"upstreamEffectiveMultiplier"`
	UpstreamMultiplierOverride  *float64                        `json:"upstreamMultiplierOverride"`
	AllowWhenUpstreamRateGteOwn bool                            `json:"allowWhenUpstreamRateGteOwn"`
	OwnGroupMultiplier          *float64                        `json:"ownGroupMultiplier"`
	RecommendedPriority         *int                            `json:"recommendedPriority"`
	RateGateStatus              string                          `json:"rateGateStatus"`
	RateGateMessage             string                          `json:"rateGateMessage"`
	CheckIntervalMinutes        int                             `json:"checkIntervalMinutes"`
	FailureThreshold            int                             `json:"failureThreshold"`
	BalanceThreshold            float64                         `json:"balanceThreshold"`
	ConsecutiveFailures         int                             `json:"consecutiveFailures"`
	LastMessage                 string                          `json:"lastMessage"`
	LastLatencyMS               *int                            `json:"lastLatencyMs"`
	LastCheckedAt               *time.Time                      `json:"lastCheckedAt"`
	NextCheckAt                 *time.Time                      `json:"nextCheckAt"`
	RecentResults               []Result                        `json:"recentResults"`
	RecentTotal                 int                             `json:"recentTotal"`
	RecentSuccess               int                             `json:"recentSuccess"`
	UptimePercent               float64                         `json:"uptimePercent"`
	TestModelID                 string                          `json:"testModelId"`
	EffectiveTestModelID        string                          `json:"effectiveTestModelId"`
	TestModelSource             string                          `json:"testModelSource"` // custom, group, global, unsupported
	EffectiveTestMode           string                          `json:"effectiveTestMode"`
	GroupStates                 []TargetState                   `json:"groupStates"`
	MediaTaskKey                string                          `json:"mediaTaskKey,omitempty"`
	DetectionGroupID            string                          `json:"detectionGroupId"`
}

type UpdateRuleRequest struct {
	ActiveCheckEnabled              *bool    `json:"activeCheckEnabled"`
	ResetUpstreamMultiplierOverride bool     `json:"resetUpstreamMultiplierOverride"`
	Enabled                         *bool    `json:"enabled"`
	CheckIntervalMinutes            *int     `json:"checkIntervalMinutes"`
	FailureThreshold                *int     `json:"failureThreshold"`
	BalanceThreshold                *float64 `json:"balanceThreshold"`
	UpstreamMultiplierOverride      *float64 `json:"upstreamMultiplierOverride"`
	TestModelID                     *string  `json:"testModelId"`
	AllowWhenUpstreamRateGteOwn     *bool    `json:"allowWhenUpstreamRateGteOwn"`
}

type BulkUpdateRuleRequest struct {
	RuleIDs              []string `json:"ruleIds"`
	Enabled              *bool    `json:"enabled"`
	CheckIntervalMinutes *int     `json:"checkIntervalMinutes"`
	FailureThreshold     *int     `json:"failureThreshold"`
	BalanceThreshold     *float64 `json:"balanceThreshold"`
}

type SetSchedulableRequest struct {
	Schedulable bool `json:"schedulable"`
}

type SetPriorityRequest struct {
	Priority int `json:"priority"`
}

type BulkSchedulableRequest struct {
	RuleIDs     []string `json:"ruleIds"`
	Schedulable bool     `json:"schedulable"`
}

type BulkRunRequest struct {
	RuleIDs []string `json:"ruleIds"`
	GroupID string   `json:"groupId,omitempty"`
}

type ResetMediaTaskRequest struct {
	Key string `json:"key"`
}

type TestModelConfig struct {
	StatusSource                  string                 `json:"statusSource"`
	UserID                        string                 `json:"-"`
	AdminAccountID                string                 `json:"-"`
	OpenAIModelID                 string                 `json:"openaiModelId"`
	AnthropicModelID              string                 `json:"anthropicModelId"`
	GrokModelID                   string                 `json:"grokModelId"`
	GroupModels                   []TestModelGroupConfig `json:"groupModels"`
	BalanceRefreshIntervalMinutes int                    `json:"balanceRefreshIntervalMinutes"`
	UpdatedAt                     time.Time              `json:"updatedAt"`
}

type UpdateTestModelConfigRequest struct {
	StatusSource                  *string                 `json:"statusSource"`
	OpenAIModelID                 *string                 `json:"openaiModelId"`
	AnthropicModelID              *string                 `json:"anthropicModelId"`
	GrokModelID                   *string                 `json:"grokModelId"`
	GroupModels                   *[]TestModelGroupConfig `json:"groupModels"`
	BalanceRefreshIntervalMinutes *int                    `json:"balanceRefreshIntervalMinutes"`
}

// TestModelGroupConfig overrides the platform default for one own group.
// The group ID is authoritative; the name is retained for a readable UI label.
type TestModelGroupConfig struct {
	IntervalMinutes int    `json:"intervalMinutes,omitempty"`
	GroupID         string `json:"groupId"`
	GroupName       string `json:"groupName"`
	ModelID         string `json:"modelId"`
	Mode            string `json:"mode,omitempty"`
	Prompt          string `json:"prompt,omitempty"`
	Size            string `json:"size,omitempty"`
	Seconds         int    `json:"seconds,omitempty"`
	Adapter         string `json:"adapter,omitempty"`
	PresetModel     string `json:"presetModel,omitempty"`
}

type TargetState struct {
	Source              string        `json:"source,omitempty"`
	SourceCheckedAt     *time.Time    `json:"sourceCheckedAt,omitempty"`
	Models              []TargetState `json:"models,omitempty"`
	RuleID              string        `json:"ruleId"`
	GroupID             string        `json:"groupId"`
	Fingerprint         string        `json:"fingerprint"`
	Status              string        `json:"status"`
	ConsecutiveFailures int           `json:"consecutiveFailures"`
	Message             string        `json:"message"`
	Model               string        `json:"model"`
	Mode                string        `json:"mode"`
	LatencyMS           *int          `json:"latencyMs"`
	CheckedAt           *time.Time    `json:"checkedAt"`
	NextCheckAt         *time.Time    `json:"nextCheckAt"`
	MediaTaskKey        string        `json:"mediaTaskKey,omitempty"`
}

type RateRule struct {
	UserID              string     `json:"-"`
	AdminAccountID      string     `json:"-"`
	Enabled             bool       `json:"enabled"`
	AutoApplyOnCheck    bool       `json:"autoApplyOnCheck"`
	UpdatePriority      bool       `json:"updatePriority"`
	StopWhenMissingRate bool       `json:"stopWhenMissingRate"`
	LastAppliedAt       *time.Time `json:"lastAppliedAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`
}

type RateRuleView struct {
	PlanVersion    string              `json:"planVersion,omitempty"`
	Rule           RateRule            `json:"rule"`
	Summary        RateApplySummary    `json:"summary"`
	Rows           []RatePlanRow       `json:"rows"`
	PriorityGroups []PriorityGroupRule `json:"priorityGroups"`
	LastResult     *RateApplyResult    `json:"lastResult"`
}

// PriorityGroupRule controls automatic priority updates for one current own group.
// A priority is recomputed only after an upstream multiplier change (or an explicit apply).
type PriorityGroupRule struct {
	UserID                string    `json:"-"`
	AdminAccountID        string    `json:"-"`
	GroupID               string    `json:"groupId"`
	GroupName             string    `json:"groupName"`
	Enabled               bool      `json:"enabled"`
	AutoApplyOnRateChange bool      `json:"autoApplyOnRateChange"`
	UpdatedAt             time.Time `json:"updatedAt"`
}

type UpdatePriorityGroupRuleRequest struct {
	Enabled               *bool `json:"enabled"`
	AutoApplyOnRateChange *bool `json:"autoApplyOnRateChange"`
}

type UpdateRateRuleRequest struct {
	Enabled             *bool `json:"enabled"`
	AutoApplyOnCheck    *bool `json:"autoApplyOnCheck"`
	UpdatePriority      *bool `json:"updatePriority"`
	StopWhenMissingRate *bool `json:"stopWhenMissingRate"`
}

type RateApplySummary struct {
	Total           int `json:"total"`
	Allowed         int `json:"allowed"`
	Blocked         int `json:"blocked"`
	Missing         int `json:"missing"`
	Skipped         int `json:"skipped"`
	WouldEnable     int `json:"wouldEnable"`
	WouldDisable    int `json:"wouldDisable"`
	PriorityChanges int `json:"priorityChanges"`
}

type RatePlanRow struct {
	RuleID                      string              `json:"ruleId"`
	ConnectionID                string              `json:"connectionId"`
	AdminAccountID              string              `json:"adminAccountId"`
	AdminAccountName            string              `json:"adminAccountName"`
	SiteID                      string              `json:"siteId"`
	SiteName                    string              `json:"siteName"`
	UpstreamGroupName           string              `json:"upstreamGroupName"`
	OwnGroups                   []string            `json:"ownGroups"`
	GroupDecisions              []RateGroupDecision `json:"groupDecisions"`
	AccountRateMultiplier       *float64            `json:"accountRateMultiplier"`
	AccountPriority             *int                `json:"accountPriority"`
	UpstreamMultiplier          *float64            `json:"upstreamMultiplier"`
	UpstreamEffectiveMultiplier *float64            `json:"upstreamEffectiveMultiplier"`
	UpstreamMultiplierOverride  *float64            `json:"upstreamMultiplierOverride"`
	AllowWhenUpstreamRateGteOwn bool                `json:"allowWhenUpstreamRateGteOwn"`
	OwnGroupMultiplier          *float64            `json:"ownGroupMultiplier"`
	CurrentSchedulable          *bool               `json:"currentSchedulable"`
	SuggestedSchedulable        bool                `json:"suggestedSchedulable"`
	CurrentPriority             *int                `json:"currentPriority"`
	SuggestedPriority           *int                `json:"suggestedPriority"`
	RateGateStatus              string              `json:"rateGateStatus"`
	RateGateMessage             string              `json:"rateGateMessage"`
	Supported                   bool                `json:"supported"`
}

type RateGroupDecision struct {
	GroupName     string   `json:"groupName"`
	OwnMultiplier *float64 `json:"ownMultiplier"`
	Allowed       bool     `json:"allowed"`
	Message       string   `json:"message"`
}

type RateApplyResult struct {
	ID              string        `json:"id"`
	UserID          string        `json:"-"`
	AdminAccountID  string        `json:"-"`
	Action          string        `json:"action"`
	Success         bool          `json:"success"`
	Message         string        `json:"message"`
	Total           int           `json:"total"`
	EnabledCount    int           `json:"enabledCount"`
	DisabledCount   int           `json:"disabledCount"`
	PriorityUpdated int           `json:"priorityUpdated"`
	SkippedCount    int           `json:"skippedCount"`
	Rows            []RatePlanRow `json:"rows"`
	CreatedAt       time.Time     `json:"createdAt"`
}

func DefaultRateRule(userID, adminAccountID string) RateRule {
	now := time.Now()
	return RateRule{
		UserID:              userID,
		AdminAccountID:      adminAccountID,
		Enabled:             false,
		AutoApplyOnCheck:    true,
		UpdatePriority:      true,
		StopWhenMissingRate: true,
		UpdatedAt:           now,
	}
}

func DefaultTestModelConfig(userID, adminAccountID string) TestModelConfig {
	return TestModelConfig{
		UserID:                        userID,
		AdminAccountID:                adminAccountID,
		OpenAIModelID:                 DefaultOpenAITestModel,
		AnthropicModelID:              DefaultAnthropicTestModel,
		GrokModelID:                   DefaultGrokTestModel,
		GroupModels:                   []TestModelGroupConfig{},
		BalanceRefreshIntervalMinutes: DefaultBalanceRefreshMinutes,
		UpdatedAt:                     time.Now(),
	}
}

func DefaultRule(userID, adminAccountID, connectionID string) Rule {
	now := time.Now()
	next := now
	return Rule{
		ID:                   connectionID,
		UserID:               userID,
		AdminAccountID:       adminAccountID,
		ConnectionID:         connectionID,
		Enabled:              true,
		CheckIntervalMinutes: DefaultCheckIntervalMinutes,
		FailureThreshold:     DefaultFailureThreshold,
		BalanceThreshold:     DefaultBalanceThreshold,
		LastStatus:           StatusUnknown,
		NextCheckAt:          &next,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
}
