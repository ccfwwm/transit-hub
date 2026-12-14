package channel_monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"transithub/backend/internal/modules/jobs"
	media "transithub/backend/internal/modules/monitor_media"
	"transithub/backend/internal/modules/my_sites"
	"transithub/backend/internal/modules/upstream"
)

type Store interface {
	EnsureSchema(ctx context.Context) error
	EnsureRulesForExistingConnections(ctx context.Context) error
	EnsureRuleForConnection(ctx context.Context, userID, adminAccountID string, conn my_sites.RealConnection) (Rule, error)
	ListRulesForWorkspace(ctx context.Context, userID, adminAccountID string) ([]Rule, error)
	GetRule(ctx context.Context, id string) (*Rule, error)
	UpdateRule(ctx context.Context, rule Rule) error
	UpdateRuleRateSettings(ctx context.Context, id string, req UpdateRuleRequest) error
	AddResult(ctx context.Context, result Result) error
	ListRecentResults(ctx context.Context, ruleID string, limit int) ([]Result, error)
	ListDueRules(ctx context.Context, limit int) ([]Rule, error)
	GetRateRule(ctx context.Context, userID, adminAccountID string) (*RateRule, error)
	SaveRateRule(ctx context.Context, rule RateRule) error
	AddRateApplyResult(ctx context.Context, result RateApplyResult) error
	GetLastRateApplyResult(ctx context.Context, userID, adminAccountID string) (*RateApplyResult, error)
	GetTestModelConfig(ctx context.Context, userID, adminAccountID string) (*TestModelConfig, error)
	SaveTestModelConfig(ctx context.Context, config TestModelConfig) error
}

type RecentResultsBatchStore interface {
	ListRecentResultsForRules(ctx context.Context, ruleIDs []string, limit int) (map[string][]Result, error)
}

type MediaTaskStore interface {
	GetMediaTask(ctx context.Context, key string) (*MediaTask, error)
	SaveMediaTask(ctx context.Context, task MediaTask) error
	ResetMediaTask(ctx context.Context, key string) error
}

type PriorityGroupStore interface {
	ListPriorityGroupRules(ctx context.Context, userID, adminAccountID string) ([]PriorityGroupRule, error)
	SavePriorityGroupRule(ctx context.Context, rule PriorityGroupRule) error
}

type ConnectionStore interface {
	ListRealConnections(ctx context.Context, userID string, adminAccountID string) ([]my_sites.RealConnection, error)
	GetRealConnection(ctx context.Context, id string, userID string, adminAccountID string) (*my_sites.RealConnection, error)
}

type StateStore interface {
	Get(ctx context.Context, userID string, adminAccountID string) (*my_sites.State, error)
}

type SessionProvider interface {
	RequireSession(ctx context.Context, userID string, adminAccountID string) (upstream.Session, error)
}

type GroupStateProvider interface {
	RefreshOwnGroups(ctx context.Context, userID string, adminAccountID string) (*my_sites.State, error)
}

type UpstreamLookup interface {
	GetSite(ctx context.Context, siteID string) (*upstream.Site, error)
	RefreshSite(ctx context.Context, siteID string) (*upstream.Site, error)
}

type MonitorPlatform interface {
	ProbeUpstreamConnection(ctx context.Context, site upstream.Site, connection my_sites.RealConnection, options AccountTestOptions) (AccountTestResult, error)
	SetSub2APIAdminAccountSchedulable(session upstream.Session, accountID string, schedulable bool) error
	ListSub2APIAdminAccounts(session upstream.Session) ([]AdminAccountStatus, error)
	UpdateSub2APIAdminAccountPriority(session upstream.Session, accountID string, priority int) error
}

type AdminAccountResolver interface {
	RequireCurrentID(ctx context.Context, userID string) (string, error)
}

type modelHealthReader interface {
	MatchConfigured(context.Context, string, string, string, string) (upstream.ModelHealth, bool)
	Page(context.Context, string, string, string, url.Values) (upstream.HealthPage, error)
}

type Service struct {
	bindingSync      monitorBindingSync
	shadowAutomation bool
	health           modelHealthReader
	jobs             *jobs.Service
	keyPolicies      *upstream.KeyPolicies
	store            Store
	conns            ConnectionStore
	states           StateStore
	sessions         SessionProvider
	groupStates      GroupStateProvider
	upstreams        UpstreamLookup
	platform         MonitorPlatform
	accounts         AdminAccountResolver
	stopScheduler    chan struct{}
	balanceRefreshes singleflight.Group
	schedulerRunMu   sync.Mutex
	priorityApplyMu  sync.Mutex
	mediaTaskMu      sync.Mutex
	runLocks         sync.Map
	mediaActive      sync.Map
	mediaWorkers     sync.Once
	mediaPollOnce    sync.Once
	mediaPollSlots   chan struct{}
	mediaQueue       []func()
	mediaQueueMu     sync.Mutex
	mediaQueueCond   *sync.Cond
	accountLoads     singleflight.Group
	oauthSyncs       singleflight.Group
	groupLoads       singleflight.Group
	groupCacheMu     sync.Mutex
	groupCache       map[string]cachedGroupState
	accountCacheMu   sync.Mutex
	accountCache     map[string]cachedAdminAccounts
}

type cachedAdminAccounts struct {
	expiresAt time.Time
	accounts  map[string]AdminAccountStatus
}

func (s *Service) invalidateAccountCache(userID, adminAccountID string) {
	s.accountCacheMu.Lock()
	delete(s.accountCache, workspaceKey(userID, adminAccountID))
	s.accountCacheMu.Unlock()
}

func NewService(store Store, conns ConnectionStore, states StateStore, upstreams UpstreamLookup, platform MonitorPlatform, accounts AdminAccountResolver) *Service {
	s := &Service{
		store:        store,
		conns:        conns,
		states:       states,
		upstreams:    upstreams,
		platform:     platform,
		accounts:     accounts,
		accountCache: make(map[string]cachedAdminAccounts),
	}
	s.mediaQueueCond = sync.NewCond(&s.mediaQueueMu)
	return s
}

func (s *Service) SetSessionProvider(provider SessionProvider) {
	s.sessions = provider
	if groupStates, ok := provider.(GroupStateProvider); ok {
		s.groupStates = groupStates
	}
}

func (s *Service) SetGroupStateProvider(provider GroupStateProvider) {
	s.groupStates = provider
}

func (s *Service) EnsureSchema(ctx context.Context) error {
	if err := s.store.EnsureSchema(ctx); err != nil {
		return err
	}
	return s.store.EnsureRulesForExistingConnections(ctx)
}

func (s *Service) Summary(ctx context.Context, userID string) (SummaryResponse, error) {
	return s.SummaryInGroup(ctx, userID, "")
}

func (s *Service) SummaryInGroup(ctx context.Context, userID, groupID string) (SummaryResponse, error) {
	return s.summaryInGroup(ctx, userID, groupID, false)
}
func (s *Service) summaryInGroup(ctx context.Context, userID, groupID string, light bool) (SummaryResponse, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return SummaryResponse{}, err
	}
	connections, err := s.conns.ListRealConnections(ctx, userID, adminAccountID)
	if err != nil {
		return SummaryResponse{}, err
	}
	rulesByConnection := make(map[string]Rule, len(connections))
	if batch, ok := s.store.(interface {
		EnsureWorkspaceRules(context.Context, string, string) error
	}); ok {
		if err = batch.EnsureWorkspaceRules(ctx, userID, adminAccountID); err != nil {
			return SummaryResponse{}, err
		}
		rules, loadErr := s.store.ListRulesForWorkspace(ctx, userID, adminAccountID)
		if loadErr != nil {
			return SummaryResponse{}, loadErr
		}
		for _, rule := range rules {
			rulesByConnection[rule.ConnectionID] = rule
		}
	} else {
		for _, conn := range connections {
			rule, loadErr := s.store.EnsureRuleForConnection(ctx, userID, adminAccountID, conn)
			if loadErr != nil {
				return SummaryResponse{}, loadErr
			}
			rulesByConnection[conn.ID] = rule
		}
	}
	if batch, ok := s.upstreams.(interface {
		MonitorSites(context.Context, string, string) (map[string]*upstream.Site, error)
	}); ok {
		sites, loadErr := batch.MonitorSites(ctx, userID, adminAccountID)
		if loadErr != nil {
			return SummaryResponse{}, loadErr
		}
		ctx = context.WithValue(ctx, monitorSitesKey{}, sites)
	}
	targetStates := map[string]map[string]TargetState{}
	if targetStore, ok := s.store.(TargetStore); ok {
		targetStates, err = targetStore.ListTargetStates(ctx, userID, adminAccountID)
		if err != nil {
			return SummaryResponse{}, err
		}
	}
	state := s.summaryState(ctx, userID, adminAccountID)
	accountsByID := s.adminAccountsByID(state)
	rateRule, err := s.ensureRateRule(ctx, userID, adminAccountID)
	if err != nil {
		return SummaryResponse{}, err
	}
	rateRows, rateSummary := s.buildRatePlan(ctx, connections, rulesByConnection, state, accountsByID, rateRule)
	if groupID = strings.TrimSpace(groupID); groupID != "" {
		selected := priorityPlanForGroup(rateRows, connections, groupID)
		rateSummary = summarizeRatePlan(selected)
		byConnection := make(map[string]*int, len(selected))
		for _, row := range selected {
			byConnection[row.ConnectionID] = row.SuggestedPriority
		}
		for i := range rateRows {
			rateRows[i].SuggestedPriority = byConnection[rateRows[i].ConnectionID]
		}
	}
	rateRowsByConnection := make(map[string]RatePlanRow, len(rateRows))
	for _, row := range rateRows {
		rateRowsByConnection[row.ConnectionID] = row
	}
	lastRateResult, _ := s.store.GetLastRateApplyResult(ctx, userID, adminAccountID)
	priorityGroups, err := s.priorityGroupRules(ctx, userID, adminAccountID, state)
	if err != nil {
		return SummaryResponse{}, err
	}
	testModelConfig, err := s.ensureTestModelConfig(ctx, userID, adminAccountID)
	if err != nil {
		return SummaryResponse{}, err
	}

	oauthAccounts := openAIOAuthAccounts(accountsByID)
	response := SummaryResponse{
		OAuthAccounts:   oauthAccountsInGroup(oauthAccounts, groupID),
		Channels:        []ChannelStatus{},
		Groups:          []GroupSummary{},
		RateRule:        RateRuleView{Rule: rateRule, Summary: rateSummary, Rows: rateRows, PriorityGroups: priorityGroups, LastResult: lastRateResult},
		TestModelConfig: testModelConfig,
	}
	var recentByRule map[string][]Result
	if light {
		recentByRule = map[string][]Result{}
	}
	if batchStore, ok := s.store.(RecentResultsBatchStore); ok {
		ruleIDs := make([]string, 0, len(connections))
		for _, conn := range connections {
			rule := rulesByConnection[conn.ID]
			if !light || rule.ActiveCheckEnabled && rule.Enabled && !rule.ManualPaused {
				ruleIDs = append(ruleIDs, rule.ID)
			}
		}
		if histories, err := batchStore.ListRecentResultsForRules(ctx, ruleIDs, 60); err == nil {
			recentByRule = histories
		}
	}
	groupMap := map[string]*GroupSummary{}
	if state != nil {
		for _, g := range state.OwnGroups {
			key := g.ID
			if key == "" {
				key = g.Name + "|" + g.Platform
			}
			groupMap[key] = &GroupSummary{GroupID: g.ID, GroupName: g.Name, Platform: g.Platform}
		}
	}
	for _, account := range oauthAccounts {
		for _, id := range account.GroupIDs {
			if group := groupMap[id]; group != nil {
				group.OAuthCount++
			}
		}
	}
	for _, conn := range connections {
		rule := rulesByConnection[conn.ID]
		row := s.channelStatusView(ctx, conn, rule, state, accountsByID, testModelConfig, channelViewContext{groupID: groupID, recent: recentByRule, targets: targetStates[rule.ID]})
		if rateRow, ok := rateRowsByConnection[conn.ID]; ok {
			applyRatePlanToChannel(&row, rateRow)
		}
		response.Channels = append(response.Channels, row)
		applyStats(&response.Stats, row)
		ids := []string{}
		for _, id := range conn.OwnGroupIDs {
			if groupMap[id] != nil {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			for _, name := range row.OwnGroups {
				matched := ""
				count := 0
				for id, g := range groupMap {
					if g.GroupName == name {
						matched = id
						count++
					}
				}
				if count == 1 {
					ids = append(ids, matched)
				} else if state == nil || state.OwnGroups == nil {
					ids = append(ids, name)
				}
			}
		}
		if len(ids) == 0 && (state == nil || state.OwnGroups == nil) {
			ids = []string{"未分组"}
		}

		for _, id := range ids {
			group := groupMap[id]
			if group == nil {
				group = &GroupSummary{GroupID: id, GroupName: id, Platform: conn.GroupType}
				groupMap[id] = group
			}
			groupRow := row
			if _, ok := s.store.(TargetStore); ok {
				t := targetFor(rule, conn, id, state, testModelConfig, targetStates[rule.ID])
				applyTargetToChannel(&groupRow, t)
				if rule.ManualPaused {
					groupRow.Status = StatusManualPaused
				}
			}
			group.Total++
			if isAvailable(groupRow) {
				group.Available++
			}
			switch groupRow.Status {
			case StatusFailed, StatusAutoPaused:
				group.Failed++
			case StatusBalancePaused:
				group.BalancePaused++
			case StatusManualPaused:
				group.ManualPaused++
			}
			if !row.Enabled {
				group.MonitorPaused++
			}
			if row.Schedulable != nil && !*row.Schedulable {
				group.DispatchPaused++
			}
			if groupRow.LastCheckedAt != nil && (group.LastCheckedAt == nil || groupRow.LastCheckedAt.After(*group.LastCheckedAt)) {
				group.LastCheckedAt = groupRow.LastCheckedAt
			}
		}
	}
	for _, group := range groupMap {
		response.Groups = append(response.Groups, *group)
	}
	sort.Slice(response.Groups, func(i, j int) bool {
		if response.Groups[i].GroupName == response.Groups[j].GroupName {
			return response.Groups[i].Platform < response.Groups[j].Platform
		}
		return response.Groups[i].GroupName < response.Groups[j].GroupName
	})
	sort.Slice(response.Channels, func(i, j int) bool {
		if response.Channels[i].Status == response.Channels[j].Status {
			return response.Channels[i].SiteName < response.Channels[j].SiteName
		}
		return statusRank(response.Channels[i].Status) < statusRank(response.Channels[j].Status)
	})
	return response, nil
}

func (s *Service) priorityGroupRules(ctx context.Context, userID, adminAccountID string, state *my_sites.State) ([]PriorityGroupRule, error) {
	priorityStore, ok := s.store.(PriorityGroupStore)
	if !ok {
		return []PriorityGroupRule{}, nil
	}
	stored, err := priorityStore.ListPriorityGroupRules(ctx, userID, adminAccountID)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]PriorityGroupRule, len(stored))
	for _, rule := range stored {
		byID[strings.TrimSpace(rule.GroupID)] = rule
	}
	result := make([]PriorityGroupRule, 0)
	if state != nil {
		for _, group := range state.OwnGroups {
			id, name := strings.TrimSpace(group.ID), strings.TrimSpace(group.Name)
			if id == "" || name == "" {
				continue
			}
			rule, ok := byID[id]
			if !ok {
				rule = PriorityGroupRule{UserID: userID, AdminAccountID: adminAccountID, GroupID: id, GroupName: name, UpdatedAt: time.Now()}
			} else {
				rule.GroupName = name
			}
			result = append(result, rule)
		}
	}
	return result, nil
}

func (s *Service) UpdatePriorityGroupRule(ctx context.Context, userID, groupID string, req UpdatePriorityGroupRuleRequest) (PriorityGroupRule, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return PriorityGroupRule{}, err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return PriorityGroupRule{}, err
	}
	groupID = strings.TrimSpace(groupID)
	var groupName string
	if state != nil {
		for _, group := range state.OwnGroups {
			if strings.TrimSpace(group.ID) == groupID {
				groupName = group.Name
				break
			}
		}
	}
	if groupName == "" {
		return PriorityGroupRule{}, requestError("admin.channelMonitor.errors.notFound")
	}
	rules, err := s.priorityGroupRules(ctx, userID, adminAccountID, state)
	if err != nil {
		return PriorityGroupRule{}, err
	}
	rule := PriorityGroupRule{UserID: userID, AdminAccountID: adminAccountID, GroupID: groupID, GroupName: groupName, UpdatedAt: time.Now()}
	for _, existing := range rules {
		if existing.GroupID == groupID {
			rule = existing
			break
		}
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if req.AutoApplyOnRateChange != nil {
		rule.AutoApplyOnRateChange = *req.AutoApplyOnRateChange
	}
	rule.UpdatedAt = time.Now()
	priorityStore, ok := s.store.(PriorityGroupStore)
	if !ok {
		return PriorityGroupRule{}, requestError("admin.channelMonitor.errors.request")
	}
	if err := priorityStore.SavePriorityGroupRule(ctx, rule); err != nil {
		return PriorityGroupRule{}, err
	}
	return rule, nil
}

func (s *Service) RunRule(ctx context.Context, ruleID string, reason string) (Result, error) {
	rule, err := s.store.GetRule(ctx, strings.TrimSpace(ruleID))
	if err != nil {
		return Result{}, err
	}
	if rule == nil {
		return Result{}, requestError("admin.channelMonitor.errors.notFound")
	}
	return s.runRule(ctx, *rule, reason)
}

func (s *Service) RunRuleForUser(ctx context.Context, userID, ruleID string, reason string) (Result, error) {
	return s.RunRuleForUserInGroup(ctx, userID, ruleID, reason, "")
}
func (s *Service) RunRuleForUserInGroup(ctx context.Context, userID, ruleID string, reason, groupID string) (Result, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Result{}, err
	}
	rule.MonitorGroupID = strings.TrimSpace(groupID)
	return s.runRule(ctx, rule, reason)
}

func (s *Service) PauseRule(ctx context.Context, userID, ruleID string) (Rule, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return Rule{}, err
	}
	defer s.invalidateAccountCache(userID, adminAccountID)
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	unlock, err := s.lockRuleAccount(ctx, rule)
	if err != nil {
		return Rule{}, err
	}
	defer unlock()
	rule, err = s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	conn, err := s.conns.GetRealConnection(ctx, rule.ConnectionID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	if state != nil && conn != nil && state.Session.Platform == upstream.PlatformSub2API && strings.TrimSpace(conn.AdminAccountID) != "" {
		if err := s.platform.SetSub2APIAdminAccountSchedulable(state.Session, conn.AdminAccountID, false); err != nil {
			return Rule{}, err
		}
		rule.DesiredSchedulable = schedulablePtr(false)
	}
	now := time.Now()
	next := now.Add(time.Duration(rule.CheckIntervalMinutes) * time.Minute)
	rule.ManualPaused = true
	rule.SchedulableManaged = false
	rule.OriginalSchedulable = nil
	rule.LastAppliedSchedulable = nil
	rule.SchedulableConflict = false
	rule.AutoEnableBlocked = true
	rule.LastStatus = StatusManualPaused
	rule.LastMessage = "手动停止"
	rule.LastCheckedAt = &now
	rule.NextCheckAt = &next
	rule.UpdatedAt = now
	if err := s.store.UpdateRule(ctx, rule); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

func (s *Service) ResumeRule(ctx context.Context, userID, ruleID string) (Result, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return Result{}, err
	}
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Result{}, err
	}
	unlock, err := s.lockRuleAccount(ctx, rule)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	rule, err = s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Result{}, err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return Result{}, err
	}
	conn, err := s.conns.GetRealConnection(ctx, rule.ConnectionID, userID, adminAccountID)
	if err != nil {
		return Result{}, err
	}
	// Resume clears the manual detection pause, but keeps dispatch disabled until
	// the first successful check confirms both the account and its balance.
	if state != nil && conn != nil && state.Session.Platform == upstream.PlatformSub2API && strings.TrimSpace(conn.AdminAccountID) != "" {
		accounts, err := s.platform.ListSub2APIAdminAccounts(state.Session)
		if err != nil {
			return Result{}, err
		}
		rule, err = s.syncAndTakeOverRule(ctx, rule, state, conn, accounts)
		if err != nil {
			return Result{}, err
		}
	}
	rule.ManualPaused = false
	rule.LastStatus = StatusManualPaused
	rule.LastMessage = "手动启动检测"
	if err := s.store.UpdateRule(ctx, rule); err != nil {
		return Result{}, err
	}
	unlock()
	return s.runRule(ctx, rule, "manual")
}

func (s *Service) UpdateRule(ctx context.Context, userID, ruleID string, req UpdateRuleRequest) (Rule, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return Rule{}, err
	}
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	unlock, err := s.lockRuleAccount(ctx, rule)
	if err != nil {
		return Rule{}, err
	}
	defer unlock()
	rule, err = s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if req.ActiveCheckEnabled != nil {
		rule.ActiveCheckEnabled = *req.ActiveCheckEnabled
	}
	if req.CheckIntervalMinutes != nil {
		rule.CheckIntervalMinutes = clampInt(*req.CheckIntervalMinutes, 1, 24*60)
	}
	if req.FailureThreshold != nil {
		rule.FailureThreshold = clampInt(*req.FailureThreshold, 1, 100)
	}
	if req.BalanceThreshold != nil {
		if *req.BalanceThreshold < 0 {
			rule.BalanceThreshold = 0
		} else {
			rule.BalanceThreshold = *req.BalanceThreshold
		}
	}
	if req.UpstreamMultiplierOverride != nil {
		value := *req.UpstreamMultiplierOverride
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return Rule{}, requestError("admin.channelMonitor.errors.invalidMultiplier")
		}
		rule.UpstreamMultiplierOverride = &value
	}
	if req.ResetUpstreamMultiplierOverride {
		rule.UpstreamMultiplierOverride = nil
	}
	if req.AllowWhenUpstreamRateGteOwn != nil {
		rule.AllowWhenUpstreamRateGteOwn = *req.AllowWhenUpstreamRateGteOwn
	}
	if req.TestModelID != nil {
		rule.TestModelID = strings.TrimSpace(*req.TestModelID)
	}
	if req.UpstreamMultiplierOverride != nil || req.ResetUpstreamMultiplierOverride || req.AllowWhenUpstreamRateGteOwn != nil {
		if err := s.store.UpdateRuleRateSettings(ctx, rule.ID, req); err != nil {
			return Rule{}, err
		}
	}
	now := time.Now()
	next := now
	rule.NextCheckAt = &next
	rule.UpdatedAt = now
	return rule, s.store.UpdateRule(ctx, rule)
}

func (s *Service) BulkUpdateRules(ctx context.Context, userID string, req BulkUpdateRuleRequest) ([]Rule, error) {
	ruleIDs := uniqueRuleIDs(req.RuleIDs)
	if len(ruleIDs) == 0 {
		return nil, requestError("admin.channelMonitor.errors.request")
	}
	updated := make([]Rule, 0, len(ruleIDs))
	batchStarted := time.Now()
	for index, ruleID := range ruleIDs {
		rule, err := s.UpdateRule(ctx, userID, ruleID, UpdateRuleRequest{
			Enabled:              req.Enabled,
			CheckIntervalMinutes: req.CheckIntervalMinutes,
			FailureThreshold:     req.FailureThreshold,
			BalanceThreshold:     req.BalanceThreshold,
		})
		if err != nil {
			return nil, err
		}
		if rule.Enabled && len(ruleIDs) > 1 {
			window := time.Duration(rule.CheckIntervalMinutes) * time.Minute
			next := batchStarted.Add(window * time.Duration(index) / time.Duration(len(ruleIDs)))
			rule.NextCheckAt = &next
			if err := s.store.UpdateRule(ctx, rule); err != nil {
				return nil, err
			}
		}
		updated = append(updated, rule)
	}
	return updated, nil
}

func (s *Service) SetRuleSchedulable(ctx context.Context, userID, ruleID string, schedulable bool) error {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return err
	}
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return err
	}
	unlock, err := s.lockRuleAccount(ctx, rule)
	if err != nil {
		return err
	}
	defer unlock()
	rule, err = s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return err
	}
	conn, err := s.conns.GetRealConnection(ctx, rule.ConnectionID, userID, adminAccountID)
	if err != nil {
		return err
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API || conn == nil || strings.TrimSpace(conn.AdminAccountID) == "" {
		return requestError("admin.channelMonitor.errors.unsupported")
	}
	if err := s.platform.SetSub2APIAdminAccountSchedulable(state.Session, conn.AdminAccountID, schedulable); err != nil {
		return err
	}
	s.invalidateAccountCache(userID, adminAccountID)
	now := time.Now()
	rule.DesiredSchedulable = schedulablePtr(schedulable)
	rule.SchedulableManaged = false
	rule.OriginalSchedulable = nil
	rule.LastAppliedSchedulable = nil
	rule.SchedulableConflict = false
	rule.AutoEnableBlocked = !schedulable
	rule.LastMessage = "手动停用分组调度"
	if schedulable {
		rule.LastMessage = "手动开启分组调度"
	}
	rule.UpdatedAt = now
	return s.store.UpdateRule(ctx, rule)
}

func (s *Service) SetRulePriority(ctx context.Context, userID, ruleID string, priority int) error {
	return s.setRulePriority(ctx, userID, ruleID, priority, "")
}

func (s *Service) SetRulePriorityInGroup(ctx context.Context, userID, ruleID string, priority int, groupID string) error {
	return s.setRulePriority(ctx, userID, ruleID, priority, strings.TrimSpace(groupID))
}

func (s *Service) setRulePriority(ctx context.Context, userID, ruleID string, priority int, groupID string) error {
	s.priorityApplyMu.Lock()
	defer s.priorityApplyMu.Unlock()
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return err
	}
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return err
	}
	unlock, err := s.lockRuleAccount(ctx, rule)
	if err != nil {
		return err
	}
	defer unlock()
	rule, err = s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return err
	}
	conn, err := s.conns.GetRealConnection(ctx, rule.ConnectionID, userID, adminAccountID)
	if err != nil {
		return err
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API || conn == nil || strings.TrimSpace(conn.AdminAccountID) == "" {
		return requestError("admin.channelMonitor.errors.unsupported")
	}
	if groupID != "" && !containsString(conn.OwnGroupIDs, groupID) {
		return requestError("admin.channelMonitor.errors.notFound")
	}
	priority = clampInt(priority, upstream.ForwardingPriorityStart, 999)
	if err := s.platform.UpdateSub2APIAdminAccountPriority(state.Session, conn.AdminAccountID, priority); err != nil {
		return err
	}
	s.invalidateAccountCache(userID, adminAccountID)
	now := time.Now()
	rule.PriorityManaged = false
	rule.OriginalPriority = nil
	rule.LastAppliedPriority = nil
	// Preserve an explicit manual choice during subsequent automatic rate changes.
	// A manual group apply deliberately returns the channel to automatic ranking.
	rule.PriorityConflict = true
	rule.LastMessage = fmt.Sprintf("手动设置优先级为 %d", priority)
	rule.UpdatedAt = now
	return s.store.UpdateRule(ctx, rule)
}

func (s *Service) SyncAndTakeOverRule(ctx context.Context, userID, ruleID string) (Rule, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return Rule{}, err
	}
	rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	if s.bindingSync != nil {
		conn, e := s.conns.GetRealConnection(ctx, rule.ConnectionID, userID, adminAccountID)
		if e != nil {
			return Rule{}, e
		}
		if conn != nil && conn.AdminAccountID != "" {
			v, e := s.bindingSync.SyncMonitorBindings(ctx, userID, adminAccountID, my_sites.MonitorBindingRequest{AccountID: conn.AdminAccountID})
			if e != nil {
				return Rule{}, e
			}
			if v.Matched == 0 {
				message := "未匹配到渠道的上游 Key 和分组"
				if len(v.Items) > 0 && v.Items[0].Message != "" {
					message = v.Items[0].Message
				}
				return Rule{}, fmt.Errorf("%s", message)
			}
		}
	}
	unlock, err := s.lockRuleAccount(ctx, rule)
	if err != nil {
		return Rule{}, err
	}
	defer unlock()
	rule, err = s.requireRule(ctx, ruleID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	conn, err := s.conns.GetRealConnection(ctx, rule.ConnectionID, userID, adminAccountID)
	if err != nil {
		return Rule{}, err
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API || conn == nil || strings.TrimSpace(conn.AdminAccountID) == "" {
		return Rule{}, requestError("admin.channelMonitor.errors.unsupported")
	}
	accounts, err := s.platform.ListSub2APIAdminAccounts(state.Session)
	if err != nil {
		return Rule{}, err
	}
	return s.syncAndTakeOverRule(ctx, rule, state, conn, accounts)
}

func (s *Service) syncAndTakeOverRule(ctx context.Context, rule Rule, state *my_sites.State, conn *my_sites.RealConnection, accounts []AdminAccountStatus) (Rule, error) {
	defer s.invalidateAccountCache(rule.UserID, rule.AdminAccountID)
	if state == nil || state.Session.Platform != upstream.PlatformSub2API || conn == nil || strings.TrimSpace(conn.AdminAccountID) == "" {
		return Rule{}, requestError("admin.channelMonitor.errors.unsupported")
	}
	var account *AdminAccountStatus
	for index := range accounts {
		if strings.TrimSpace(accounts[index].ID) == strings.TrimSpace(conn.AdminAccountID) {
			account = &accounts[index]
			break
		}
	}
	if account == nil {
		return Rule{}, requestError("admin.channelMonitor.errors.accountNotFound")
	}
	if account.Schedulable == nil {
		return Rule{}, requestError("admin.channelMonitor.errors.stateUnavailable")
	}
	if (rule.PriorityManaged || rule.PriorityConflict) && account.Priority == nil {
		return Rule{}, requestError("admin.channelMonitor.errors.stateUnavailable")
	}
	if *account.Schedulable {
		if err := s.platform.SetSub2APIAdminAccountSchedulable(state.Session, conn.AdminAccountID, false); err != nil {
			return Rule{}, err
		}
	}
	rule.SchedulableManaged = true
	rule.SchedulableConflict = false
	rule.OriginalSchedulable = cloneBool(account.Schedulable)
	rule.LastAppliedSchedulable = schedulablePtr(false)
	rule.DesiredSchedulable = schedulablePtr(false)
	rule.AutoEnableBlocked = true
	if rule.PriorityManaged || rule.PriorityConflict {
		rule.PriorityManaged = true
		rule.PriorityConflict = false
		rule.OriginalPriority = cloneInt(account.Priority)
		rule.LastAppliedPriority = cloneInt(account.Priority)
	}
	rule.LastMessage = "已同步远端状态并重新接管；等待检测成功后恢复调度"
	now := time.Now()
	rule.LastCheckedAt = &now
	rule.UpdatedAt = now
	if err := s.store.UpdateRule(ctx, rule); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

func (s *Service) BulkSyncAndTakeOverRules(ctx context.Context, userID string, req BulkRunRequest) ([]Rule, error) {
	ruleIDs := uniqueRuleIDs(req.RuleIDs)
	if len(ruleIDs) == 0 {
		return nil, requestError("admin.channelMonitor.errors.request")
	}
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return nil, err
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		return nil, err
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API {
		return nil, requestError("admin.channelMonitor.errors.unsupported")
	}
	connections, err := s.conns.ListRealConnections(ctx, userID, adminAccountID)
	if err != nil {
		return nil, err
	}
	connectionsByID := make(map[string]*my_sites.RealConnection, len(connections))
	for index := range connections {
		connectionsByID[connections[index].ID] = &connections[index]
	}
	accounts, err := s.platform.ListSub2APIAdminAccounts(state.Session)
	if err != nil {
		return nil, err
	}
	rules := make([]Rule, 0, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		rule, err := s.requireRule(ctx, ruleID, userID, adminAccountID)
		if err != nil {
			return nil, err
		}
		conn := connectionsByID[rule.ConnectionID]
		if conn == nil || strings.TrimSpace(conn.AdminAccountID) == "" {
			continue
		}
		rule, err = s.syncAndTakeOverRule(ctx, rule, state, conn, accounts)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

func (s *Service) BulkSetSchedulable(ctx context.Context, userID string, req BulkSchedulableRequest) error {
	ruleIDs := uniqueRuleIDs(req.RuleIDs)
	if len(ruleIDs) == 0 {
		return requestError("admin.channelMonitor.errors.request")
	}
	for _, ruleID := range ruleIDs {
		if err := s.SetRuleSchedulable(ctx, userID, ruleID, req.Schedulable); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) BulkRunRules(ctx context.Context, userID string, req BulkRunRequest) ([]Result, error) {
	ruleIDs := uniqueRuleIDs(req.RuleIDs)
	if len(ruleIDs) == 0 {
		return nil, requestError("admin.channelMonitor.errors.request")
	}
	results := make([]Result, 0, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		result, err := s.RunRuleForUserInGroup(ctx, userID, ruleID, "manual", req.GroupID)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

func (s *Service) RateRuleView(ctx context.Context, userID string) (RateRuleView, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return RateRuleView{}, err
	}
	rule, err := s.ensureRateRule(ctx, userID, adminAccountID)
	if err != nil {
		return RateRuleView{}, err
	}
	connections, rulesByConnection, state, accountsByID, err := s.rateRuleContext(ctx, userID, adminAccountID, false)
	if err != nil {
		return RateRuleView{}, err
	}
	rows, summary := s.buildRatePlan(ctx, connections, rulesByConnection, state, accountsByID, rule)
	last, _ := s.store.GetLastRateApplyResult(ctx, userID, adminAccountID)
	priorityGroups, err := s.priorityGroupRules(ctx, userID, adminAccountID, state)
	if err != nil {
		return RateRuleView{}, err
	}
	return RateRuleView{Rule: rule, Summary: summary, Rows: rows, PriorityGroups: priorityGroups, LastResult: last}, nil
}

func (s *Service) UpdateRateRule(ctx context.Context, userID string, req UpdateRateRuleRequest) (RateRule, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return RateRule{}, err
	}
	rule, err := s.ensureRateRule(ctx, userID, adminAccountID)
	if err != nil {
		return RateRule{}, err
	}
	disableRequested := req.Enabled != nil && !*req.Enabled && rule.Enabled
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if req.AutoApplyOnCheck != nil {
		rule.AutoApplyOnCheck = *req.AutoApplyOnCheck
	}
	if req.UpdatePriority != nil {
		rule.UpdatePriority = *req.UpdatePriority
	}
	if req.StopWhenMissingRate != nil {
		rule.StopWhenMissingRate = *req.StopWhenMissingRate
	}
	if disableRequested {
		if err := s.restoreManagedRateOverrides(ctx, userID, adminAccountID); err != nil {
			return RateRule{}, err
		}
	}
	rule.UpdatedAt = time.Now()
	if err := s.store.SaveRateRule(ctx, rule); err != nil {
		return RateRule{}, err
	}
	// Keep the legacy workspace-level editor useful: its enable/auto fields are
	// propagated to every own group. Individual group switches can then narrow
	// the behavior without changing the global defaults.
	if priorityStore, ok := s.store.(PriorityGroupStore); ok {
		state, stateErr := s.workspaceState(ctx, userID, adminAccountID)
		if stateErr == nil {
			for _, group := range state.OwnGroups {
				id, name := strings.TrimSpace(group.ID), strings.TrimSpace(group.Name)
				if id == "" {
					continue
				}
				groupRule := PriorityGroupRule{UserID: userID, AdminAccountID: adminAccountID, GroupID: id, GroupName: name, Enabled: rule.Enabled, AutoApplyOnRateChange: rule.AutoApplyOnCheck, UpdatedAt: time.Now()}
				if existing, found := findPriorityGroupRule(ctx, priorityStore, userID, adminAccountID, id); found {
					groupRule = existing
					if req.Enabled != nil {
						groupRule.Enabled = rule.Enabled
					}
					if req.AutoApplyOnCheck != nil {
						groupRule.AutoApplyOnRateChange = rule.AutoApplyOnCheck
					}
					groupRule.GroupName = name
					groupRule.UpdatedAt = time.Now()
				}
				_ = priorityStore.SavePriorityGroupRule(ctx, groupRule)
			}
		}
	}
	return rule, nil
}

func findPriorityGroupRule(ctx context.Context, store PriorityGroupStore, userID, adminAccountID, groupID string) (PriorityGroupRule, bool) {
	rules, err := store.ListPriorityGroupRules(ctx, userID, adminAccountID)
	if err != nil {
		return PriorityGroupRule{}, false
	}
	for _, rule := range rules {
		if rule.GroupID == groupID {
			return rule, true
		}
	}
	return PriorityGroupRule{}, false
}

func (s *Service) restoreManagedRateOverrides(ctx context.Context, userID, adminAccountID string) error {
	defer s.invalidateAccountCache(userID, adminAccountID)
	connections, rulesByConnection, state, accountsByID, err := s.rateRuleContext(ctx, userID, adminAccountID, true)
	if err != nil {
		return err
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API {
		return requestError("admin.channelMonitor.errors.unsupported")
	}
	for _, conn := range connections {
		monitorRule, ok := rulesByConnection[conn.ID]
		if !ok || (!monitorRule.SchedulableManaged && !monitorRule.PriorityManaged) {
			continue
		}
		account, ok := accountsByID[strings.TrimSpace(conn.AdminAccountID)]
		if !ok {
			continue
		}
		changed := false
		if monitorRule.SchedulableManaged {
			if monitorRule.LastAppliedSchedulable == nil || account.Schedulable == nil || *account.Schedulable != *monitorRule.LastAppliedSchedulable {
				monitorRule.SchedulableConflict = true
			} else if monitorRule.OriginalSchedulable != nil && *account.Schedulable != *monitorRule.OriginalSchedulable {
				if err := s.platform.SetSub2APIAdminAccountSchedulable(state.Session, conn.AdminAccountID, *monitorRule.OriginalSchedulable); err != nil {
					return err
				}
				monitorRule.SchedulableManaged = false
				monitorRule.OriginalSchedulable = nil
				monitorRule.LastAppliedSchedulable = nil
				monitorRule.SchedulableConflict = false
				changed = true
			}
		}
		if monitorRule.PriorityManaged {
			if monitorRule.LastAppliedPriority == nil || account.Priority == nil || *account.Priority != *monitorRule.LastAppliedPriority {
				monitorRule.PriorityConflict = true
			} else if monitorRule.OriginalPriority != nil {
				restore := max(*monitorRule.OriginalPriority, upstream.ForwardingPriorityStart)
				if *account.Priority != restore {
					if err := s.platform.UpdateSub2APIAdminAccountPriority(state.Session, conn.AdminAccountID, restore); err != nil {
						return err
					}
				}
				monitorRule.PriorityManaged = false
				monitorRule.OriginalPriority = nil
				monitorRule.LastAppliedPriority = nil
				monitorRule.PriorityConflict = false
				changed = true
			}
		}
		if changed || monitorRule.SchedulableConflict || monitorRule.PriorityConflict {
			monitorRule.UpdatedAt = time.Now()
			if monitorRule.SchedulableConflict || monitorRule.PriorityConflict {
				monitorRule.LastMessage = "远端状态已被手动修改，自动规则未覆盖"
			}
			if err := s.store.UpdateRule(ctx, monitorRule); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) UpdateTestModelConfig(ctx context.Context, userID string, req UpdateTestModelConfigRequest) (TestModelConfig, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return TestModelConfig{}, err
	}
	config, err := s.ensureTestModelConfig(ctx, userID, adminAccountID)
	if err != nil {
		return TestModelConfig{}, err
	}
	if req.StatusSource != nil {
		if *req.StatusSource != "upstream" && *req.StatusSource != "active" {
			return TestModelConfig{}, fmt.Errorf("无效状态来源")
		}
		config.StatusSource = upstreamStatusSource
	}
	if req.OpenAIModelID != nil {
		config.OpenAIModelID = defaultIfBlank(*req.OpenAIModelID, DefaultOpenAITestModel)
	}
	if req.AnthropicModelID != nil {
		config.AnthropicModelID = defaultIfBlank(*req.AnthropicModelID, DefaultAnthropicTestModel)
	}
	if req.GrokModelID != nil {
		config.GrokModelID = defaultIfBlank(*req.GrokModelID, DefaultGrokTestModel)
	}
	if req.GroupModels != nil {
		config.GroupModels, err = normalizeGroupModelConfigs(*req.GroupModels)
		if err != nil {
			return TestModelConfig{}, err
		}
		state, stateErr := s.workspaceState(ctx, userID, adminAccountID)
		if stateErr != nil {
			return TestModelConfig{}, stateErr
		}
		owned := make(map[string]struct{})
		if state != nil {
			for _, group := range state.OwnGroups {
				if id := strings.TrimSpace(group.ID); id != "" {
					owned[id] = struct{}{}
				}
			}
		}
		for _, group := range config.GroupModels {
			if _, ok := owned[group.GroupID]; !ok {
				return TestModelConfig{}, requestError("admin.channelMonitor.errors.request")
			}
		}
	}
	if req.BalanceRefreshIntervalMinutes != nil {
		config.BalanceRefreshIntervalMinutes = clampInt(*req.BalanceRefreshIntervalMinutes, 1, 24*60)
	}
	config.UpdatedAt = time.Now()
	if err := s.store.SaveTestModelConfig(ctx, config); err != nil {
		return TestModelConfig{}, err
	}
	s.invalidateAccountCache(userID, adminAccountID)
	s.invalidateGroupCache(userID, adminAccountID)
	saved, err := s.store.GetTestModelConfig(ctx, userID, adminAccountID)
	if err != nil {
		return TestModelConfig{}, err
	}
	if saved != nil {
		return *saved, nil
	}
	return config, nil
}

func (s *Service) PreviewRateRule(ctx context.Context, userID string) (RateRuleView, error) {
	return s.RateRuleView(ctx, userID)
}

func (s *Service) ApplyRateRule(ctx context.Context, userID string, action string) (RateApplyResult, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return RateApplyResult{}, err
	}
	return s.applyRateRuleForWorkspace(ctx, userID, adminAccountID, action)
}

// ApplyPriorityRule applies only account priorities for the selected own group.
// It is intentionally separate from the dispatch/rate gate so the UI action cannot
// silently enable or disable channels.
func (s *Service) ApplyPriorityRule(ctx context.Context, userID, groupID, action string) (RateApplyResult, error) {
	adminAccountID, err := s.currentAdminAccountID(ctx, userID)
	if err != nil {
		return RateApplyResult{}, err
	}
	return s.applyPriorityForGroup(ctx, userID, adminAccountID, strings.TrimSpace(groupID), "", action)
}

// ApplyPriorityAfterSync is called by upstream.AfterSync. It only runs when the
// synchronized upstream metrics contain a changed multiplier and only for groups
// explicitly enabled for automatic priority updates.
func (s *Service) ApplyPriorityAfterSync(ctx context.Context, userID, adminAccountID, siteID string, oldMetrics, newMetrics upstream.Metrics) {
	if !metricsMultiplierChanged(oldMetrics, newMetrics) {
		return
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil || state == nil {
		return
	}
	rules, err := s.priorityGroupRules(ctx, userID, adminAccountID, state)
	if err != nil {
		return
	}
	for _, rule := range rules {
		if !rule.Enabled || !rule.AutoApplyOnRateChange {
			continue
		}
		if result, err := s.applyPriorityForGroup(ctx, userID, adminAccountID, rule.GroupID, siteID, "rate-change"); err != nil {
			log.Printf("[channel-monitor] priority apply after rate change failed group_id=%s err=%v", rule.GroupID, err)
		} else if !result.Success {
			log.Printf("[channel-monitor] priority apply after rate change incomplete group_id=%s message=%s", rule.GroupID, result.Message)
		}
	}
}

func metricsMultiplierChanged(oldMetrics, newMetrics upstream.Metrics) bool {
	oldByKey := map[string]float64{}
	for _, group := range oldMetrics.Groups {
		if group.Multiplier != nil {
			oldByKey[group.ID+"|"+group.Name] = *group.Multiplier
		}
	}
	for _, group := range newMetrics.Groups {
		if group.Multiplier == nil {
			continue
		}
		old, ok := oldByKey[group.ID+"|"+group.Name]
		if !ok || old != *group.Multiplier {
			return true
		}
	}
	return false
}

func (s *Service) applyPriorityForGroup(ctx context.Context, userID, adminAccountID, groupID, siteID, action string) (RateApplyResult, error) {
	defer s.invalidateAccountCache(userID, adminAccountID)
	s.priorityApplyMu.Lock()
	defer s.priorityApplyMu.Unlock()
	connections, rulesByConnection, state, accountsByID, err := s.rateRuleContext(ctx, userID, adminAccountID, true)
	if err != nil {
		return RateApplyResult{}, err
	}
	if accountsByID == nil {
		return RateApplyResult{}, fmt.Errorf("远端账号列表读取失败，将重试优先级调整")
	}
	rateRule, err := s.ensureRateRule(ctx, userID, adminAccountID)
	if err != nil {
		return RateApplyResult{}, err
	}
	rows, _ := s.buildRatePlan(ctx, connections, rulesByConnection, state, accountsByID, rateRule)
	if groupID == "" {
		return RateApplyResult{}, requestError("admin.channelMonitor.errors.selectPriorityGroup")
	}
	groupExists := false
	if state != nil {
		for _, group := range state.OwnGroups {
			if strings.TrimSpace(group.ID) == groupID {
				groupExists = true
				break
			}
		}
	}
	if !groupExists {
		return RateApplyResult{}, requestError("admin.channelMonitor.errors.notFound")
	}
	filtered := priorityPlanForGroup(rows, connections, groupID)
	// A changed site triggers re-ranking of the entire affected group, not just
	// that site's channels. Unrelated groups must not be touched.
	if siteID != "" {
		affected := false
		for _, row := range filtered {
			if row.SiteID == siteID {
				affected = true
				break
			}
		}
		if !affected {
			return RateApplyResult{Success: true, Rows: []RatePlanRow{}}, nil
		}
	}
	result := RateApplyResult{ID: newResultID(), UserID: userID, AdminAccountID: adminAccountID, Action: action, Success: true, Message: "优先级已应用", Total: len(filtered), Rows: filtered, CreatedAt: time.Now()}
	if result.Action == "" {
		result.Action = "manual"
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API {
		return RateApplyResult{}, requestError("admin.channelMonitor.errors.unsupported")
	}
	for _, row := range filtered {
		if !row.Supported || row.SuggestedPriority == nil {
			result.SkippedCount++
			if action == "membership-change" && row.Supported && row.SuggestedPriority == nil {
				result.Success = false
				result.Message = "部分账号缺少实际倍率，等待上游同步后重试优先级"
			}
			continue
		}
		rule, hasRule := rulesByConnection[row.ConnectionID]
		if (action == "rate-change" || action == "membership-change") && hasRule && (rule.PriorityConflict ||
			(rule.PriorityManaged && rule.LastAppliedPriority != nil && row.CurrentPriority != nil && *rule.LastAppliedPriority != *row.CurrentPriority)) {
			result.SkippedCount++
			continue
		}
		if row.CurrentPriority != nil && *row.CurrentPriority == *row.SuggestedPriority {
			if action != "rate-change" && action != "membership-change" && hasRule && rule.PriorityConflict {
				rule.PriorityConflict = false
				rule.PriorityManaged = true
				rule.LastAppliedPriority = cloneInt(row.SuggestedPriority)
				rule.UpdatedAt = time.Now()
				if err := s.store.UpdateRule(ctx, rule); err != nil {
					result.Success = false
					result.Message = "admin.channelMonitor.errors.prioritySaveFailed"
				}
			}
			continue
		}
		if err := s.platform.UpdateSub2APIAdminAccountPriority(state.Session, row.AdminAccountID, *row.SuggestedPriority); err != nil {
			result.Success = false
			result.Message = err.Error()
			result.SkippedCount++
			continue
		}
		result.PriorityUpdated++
		if rule, ok := rulesByConnection[row.ConnectionID]; ok {
			if !rule.PriorityManaged {
				rule.OriginalPriority = cloneInt(row.CurrentPriority)
			}
			rule.PriorityManaged = true
			rule.LastAppliedPriority = cloneInt(row.SuggestedPriority)
			rule.PriorityConflict = false
			rule.UpdatedAt = time.Now()
			if err := s.store.UpdateRule(ctx, rule); err != nil {
				result.Success = false
				result.Message = "admin.channelMonitor.errors.prioritySaveFailed"
			}
		}
	}
	if result.Success {
		result.Message = fmt.Sprintf("优先级变更完成：更新 %d 个，跳过 %d 个，已符合排序 %d 个", result.PriorityUpdated, result.SkippedCount, result.Total-result.PriorityUpdated-result.SkippedCount)
	}
	if err := s.store.AddRateApplyResult(ctx, result); err != nil {
		return RateApplyResult{}, err
	}
	return result, nil
}

// Priority ranking is independent of dispatch eligibility. A paused channel's
// priority can still be edited without enabling it or bypassing health checks.
func priorityPlanForGroup(rows []RatePlanRow, connections []my_sites.RealConnection, groupID string) []RatePlanRow {
	connectionsByID := make(map[string]my_sites.RealConnection, len(connections))
	for _, conn := range connections {
		connectionsByID[conn.ID] = conn
	}
	// Sub2API stores priority on an account, shared by all its groups. Rank
	// the connected groups together so two group jobs cannot oscillate the
	// priority of the same account. Unrelated groups remain independent.
	component := map[string]bool{groupID: true}
	changed := true
	for changed {
		changed = false
		for _, c := range connections {
			linked := false
			for _, g := range c.OwnGroupIDs {
				if component[g] {
					linked = true
					break
				}
			}
			if linked {
				for _, g := range c.OwnGroupIDs {
					if !component[g] {
						component[g] = true
						changed = true
					}
				}
			}
		}
	}
	selected := make([]RatePlanRow, 0, len(rows))
	for _, row := range rows {
		linked := false
		for _, g := range connectionsByID[row.ConnectionID].OwnGroupIDs {
			if component[g] {
				linked = true
				break
			}
		}
		if !linked {
			continue
		}
		row.SuggestedPriority = nil
		selected = append(selected, row)
	}
	valid := func(row RatePlanRow) bool {
		return row.Supported && row.UpstreamEffectiveMultiplier != nil &&
			!math.IsNaN(*row.UpstreamEffectiveMultiplier) && !math.IsInf(*row.UpstreamEffectiveMultiplier, 0) && *row.UpstreamEffectiveMultiplier >= 0
	}
	sort.SliceStable(selected, func(i, j int) bool {
		left, right := selected[i], selected[j]
		if valid(left) != valid(right) {
			return valid(left)
		}
		if valid(left) && !ratesEqual(*left.UpstreamEffectiveMultiplier, *right.UpstreamEffectiveMultiplier) {
			return *left.UpstreamEffectiveMultiplier < *right.UpstreamEffectiveMultiplier
		}
		return left.AdminAccountID < right.AdminAccountID
	})
	priority := upstream.ForwardingPriorityStart - 1
	var lastRate *float64
	for i := range selected {
		if !valid(selected[i]) {
			continue
		}
		if lastRate == nil || !ratesEqual(*lastRate, *selected[i].UpstreamEffectiveMultiplier) {
			priority++
			lastRate = selected[i].UpstreamEffectiveMultiplier
		}
		selected[i].SuggestedPriority = cloneInt(&priority)
	}
	filtered := make([]RatePlanRow, 0, len(selected))
	for _, row := range selected {
		if containsString(connectionsByID[row.ConnectionID].OwnGroupIDs, groupID) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func (s *Service) applyRateRuleForWorkspace(ctx context.Context, userID, adminAccountID, action string) (RateApplyResult, error) {
	defer s.invalidateAccountCache(userID, adminAccountID)
	rule, err := s.ensureRateRule(ctx, userID, adminAccountID)
	if err != nil {
		return RateApplyResult{}, err
	}
	connections, rulesByConnection, state, accountsByID, err := s.rateRuleContext(ctx, userID, adminAccountID, true)
	if err != nil {
		return RateApplyResult{}, err
	}
	rows, _ := s.buildRatePlan(ctx, connections, rulesByConnection, state, accountsByID, rule)
	now := time.Now()
	result := RateApplyResult{
		ID:             newResultID(),
		UserID:         userID,
		AdminAccountID: adminAccountID,
		Action:         strings.TrimSpace(action),
		Success:        true,
		Message:        "倍率规则已应用",
		Total:          len(rows),
		Rows:           rows,
		CreatedAt:      now,
	}
	if result.Action == "" {
		result.Action = "manual"
	}
	if !rule.Enabled {
		result.Message = "倍率规则未启用"
		for _, row := range rows {
			if row.RateGateStatus == RateGateSkipped {
				result.SkippedCount++
			}
		}
		_ = s.store.AddRateApplyResult(ctx, result)
		return result, nil
	}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API {
		return RateApplyResult{}, requestError("admin.channelMonitor.errors.unsupported")
	}

	for _, row := range rows {
		if !row.Supported || row.RateGateStatus == RateGateSkipped {
			result.SkippedCount++
			continue
		}
		target := row.SuggestedSchedulable
		current := row.CurrentSchedulable
		monitorRule, hasMonitorRule := rulesByConnection[row.ConnectionID]
		if hasMonitorRule && monitorRule.AutoEnableBlocked && target {
			target = false
			row.SuggestedSchedulable = false
			row.RateGateMessage = "已同步接管，自动开启调度保持关闭"
		}
		if hasMonitorRule && monitorRule.SchedulableConflict {
			// A direct change in Sub2API always wins until the user explicitly
			// changes the channel state in TransitHub.
		} else if monitorRule.SchedulableManaged && monitorRule.LastAppliedSchedulable != nil && current != nil && *current != *monitorRule.LastAppliedSchedulable {
			monitorRule.SchedulableConflict = true
			monitorRule.LastMessage = "检测到远端手动调整分组调度，自动规则已停止覆盖"
			monitorRule.UpdatedAt = now
			_ = s.store.UpdateRule(ctx, monitorRule)
		} else if current == nil || *current != target {
			if err := s.platform.SetSub2APIAdminAccountSchedulable(state.Session, row.AdminAccountID, target); err != nil {
				result.Success = false
				result.Message = err.Error()
				continue
			}
			if target {
				result.EnabledCount++
			} else {
				result.DisabledCount++
			}
			if hasMonitorRule {
				if !monitorRule.SchedulableManaged {
					monitorRule.OriginalSchedulable = cloneBool(current)
				}
				monitorRule.SchedulableManaged = true
				monitorRule.LastAppliedSchedulable = schedulablePtr(target)
				monitorRule.SchedulableConflict = false
				monitorRule.DesiredSchedulable = schedulablePtr(target)
				monitorRule.LastMessage = row.RateGateMessage
				monitorRule.UpdatedAt = now
				_ = s.store.UpdateRule(ctx, monitorRule)
			}
		}
		if rule.UpdatePriority && target && row.SuggestedPriority != nil {
			if hasMonitorRule && monitorRule.PriorityConflict {
				// Preserve the administrator's direct priority override.
			} else if monitorRule.PriorityManaged && monitorRule.LastAppliedPriority != nil && row.CurrentPriority != nil && *row.CurrentPriority != *monitorRule.LastAppliedPriority {
				monitorRule.PriorityConflict = true
				monitorRule.LastMessage = "检测到远端手动调整优先级，自动规则已停止覆盖"
				monitorRule.UpdatedAt = now
				_ = s.store.UpdateRule(ctx, monitorRule)
			} else if row.CurrentPriority == nil || *row.CurrentPriority != *row.SuggestedPriority {
				if err := s.platform.UpdateSub2APIAdminAccountPriority(state.Session, row.AdminAccountID, *row.SuggestedPriority); err != nil {
					result.Success = false
					result.Message = err.Error()
					continue
				}
				result.PriorityUpdated++
				if hasMonitorRule {
					if !monitorRule.PriorityManaged {
						monitorRule.OriginalPriority = cloneInt(row.CurrentPriority)
					}
					monitorRule.PriorityManaged = true
					monitorRule.LastAppliedPriority = cloneInt(row.SuggestedPriority)
					monitorRule.PriorityConflict = false
					monitorRule.UpdatedAt = now
					_ = s.store.UpdateRule(ctx, monitorRule)
				}
			}
		}
	}
	rule.LastAppliedAt = &now
	rule.UpdatedAt = now
	_ = s.store.SaveRateRule(ctx, rule)
	if err := s.store.AddRateApplyResult(ctx, result); err != nil {
		return RateApplyResult{}, err
	}
	return result, nil
}

func (s *Service) RunDue(ctx context.Context, limit int) int {
	return s.runDue(ctx, limit, 1)
}

func (s *Service) runDue(ctx context.Context, limit, workers int) int {
	if !s.schedulerRunMu.TryLock() {
		log.Printf("[channel-monitor] previous scheduler batch still running; skipped overlapping batch")
		return 0
	}
	defer s.schedulerRunMu.Unlock()

	if limit <= 0 {
		limit = 20
	}
	workers = clampInt(workers, 1, limit)
	if err := s.store.EnsureRulesForExistingConnections(ctx); err != nil {
		log.Printf("[channel-monitor] ensure rules failed: %v", err)
	}
	rules, err := s.store.ListDueRules(ctx, limit)
	if err != nil {
		log.Printf("[channel-monitor] list due rules failed: %v", err)
		return 0
	}
	type dueResult struct {
		rule   Rule
		result Result
		err    error
	}
	jobs := make(chan Rule)
	results := make(chan dueResult, len(rules))
	var waitGroup sync.WaitGroup
	for range workers {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for rule := range jobs {
				result, err := s.runRule(ctx, rule, "scheduled")
				results <- dueResult{rule: rule, result: result, err: err}
			}
		}()
	}
	go func() {
		for _, rule := range rules {
			jobs <- rule
		}
		close(jobs)
		waitGroup.Wait()
		close(results)
	}()

	checked := 0
	for outcome := range results {
		if outcome.err != nil {
			log.Printf("[channel-monitor] run rule failed rule_id=%s err=%v", outcome.rule.ID, outcome.err)
			continue
		}
		checked++
	}
	return checked
}

func (s *Service) StartScheduler(ctx context.Context) {
	if s.stopScheduler != nil {
		return
	}
	s.stopScheduler = make(chan struct{})
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopScheduler:
				return
			case <-ticker.C:
				s.recoverMediaTasks(ctx)
				s.runDue(context.Background(), 30, 5)
			}
		}
	}()
}

func (s *Service) StopScheduler() {
	if s.stopScheduler != nil {
		close(s.stopScheduler)
		s.stopScheduler = nil
	}
}

func workspaceKey(userID, adminAccountID string) string {
	return strings.TrimSpace(userID) + "|" + strings.TrimSpace(adminAccountID)
}

func (s *Service) skipDisabledUpstream(ctx context.Context, rule Rule, reason string) (Result, error) {
	if reason != "scheduled" {
		return Result{}, upstream.ErrSiteDisabled
	}
	now := time.Now()
	next := now.Add(time.Duration(rule.CheckIntervalMinutes) * time.Minute)
	rule.NextCheckAt = &next
	rule.UpdatedAt = now
	return Result{}, s.store.UpdateRule(ctx, rule)
}

func (s *Service) runRuleLegacy(ctx context.Context, rule Rule, reason string) (Result, error) {
	started := time.Now()
	result := Result{
		ID:           newResultID(),
		RuleID:       rule.ID,
		ConnectionID: rule.ConnectionID,
		StartedAt:    started,
		CreatedAt:    started,
		Action:       reason,
	}
	finish := func(status string, success bool, message string, latency *int, model string) (Result, error) {
		now := time.Now()
		next := now.Add(time.Duration(rule.CheckIntervalMinutes) * time.Minute)
		if status == StatusGenerating {
			next = now.Add(10 * time.Second)
		}
		result.Status = status
		result.Success = success
		result.Message = message
		result.LatencyMS = latency
		result.Model = model
		result.FinishedAt = now
		rule.LastStatus = status
		rule.LastMessage = message
		rule.LastLatencyMS = latency
		rule.LastCheckedAt = &now
		rule.NextCheckAt = &next
		rule.UpdatedAt = now
		if err := s.store.UpdateRule(ctx, rule); err != nil {
			return Result{}, err
		}
		if err := s.store.AddResult(ctx, result); err != nil {
			return Result{}, err
		}
		return result, nil
	}

	if !rule.Enabled && reason != "manual" {
		return finish(StatusUnknown, true, "监控规则已停用", nil, "")
	}
	if rule.ManualPaused {
		return finish(StatusManualPaused, true, "手动停止中，自动恢复已暂停", nil, "")
	}
	conn, err := s.conns.GetRealConnection(ctx, rule.ConnectionID, rule.UserID, rule.AdminAccountID)
	if err != nil {
		return Result{}, err
	}
	if conn == nil {
		return finish(StatusFailed, false, "真实对接记录不存在", nil, "")
	}
	previousStatus := rule.LastStatus
	setSchedulableOnTransition := func(schedulable bool) error {
		if strings.TrimSpace(conn.AdminAccountID) == "" {
			return requestError("admin.channelMonitor.errors.unsupported")
		}
		state, stateErr := s.workspaceState(ctx, rule.UserID, rule.AdminAccountID)
		if stateErr != nil {
			return stateErr
		}
		if state == nil || state.Session.Platform != upstream.PlatformSub2API {
			return requestError("admin.channelMonitor.errors.unsupported")
		}
		if err := s.platform.SetSub2APIAdminAccountSchedulable(state.Session, conn.AdminAccountID, schedulable); err != nil {
			return err
		}
		rule.DesiredSchedulable = schedulablePtr(schedulable)
		if !rule.SchedulableManaged {
			rule.OriginalSchedulable = schedulablePtr(!schedulable)
		}
		rule.SchedulableManaged = true
		rule.LastAppliedSchedulable = schedulablePtr(schedulable)
		rule.SchedulableConflict = false
		return nil
	}
	disableOnTransition := func() (bool, error) {
		if isMonitorDispatchPaused(previousStatus) {
			return false, nil
		}
		return true, setSchedulableOnTransition(false)
	}
	testModelConfig, err := s.ensureTestModelConfig(ctx, rule.UserID, rule.AdminAccountID)
	if err != nil {
		return Result{}, err
	}
	site, err := s.monitorSite(ctx, conn.UpstreamSiteID)
	if err != nil {
		return Result{}, err
	}
	if site == nil {
		return finish(StatusFailed, false, "上游站点不存在", nil, "")
	}
	if site.IsDisabled() {
		return s.skipDisabledUpstream(ctx, rule, reason)
	}
	if refreshedSite, refreshErr := s.refreshSiteBalanceIfStale(ctx, site, testModelConfig.BalanceRefreshIntervalMinutes); refreshErr != nil {
		message := "余额刷新失败：" + refreshErr.Error()
		if isMonitorDispatchPaused(previousStatus) {
			rule.ConsecutiveFailures = 0
			return finish(previousStatus, false, message+"；保持自动停止", nil, "")
		}
		rule.ConsecutiveFailures++
		if rule.ConsecutiveFailures >= rule.FailureThreshold {
			changed, changeErr := disableOnTransition()
			if changeErr != nil {
				return finish(StatusFailed, false, message+"；自动停止失败："+changeErr.Error(), nil, "")
			}
			rule.ConsecutiveFailures = 0
			if !changed {
				return finish(StatusAutoPaused, false, fmt.Sprintf("%s；连续失败达到 %d 次，保持自动停止", message, rule.FailureThreshold), nil, "")
			}
			return finish(StatusAutoPaused, false, fmt.Sprintf("%s；连续失败达到 %d 次，已自动停止", message, rule.FailureThreshold), nil, "")
		}
		return finish(StatusFailed, false, message, nil, "")
	} else if refreshedSite != nil {
		site = refreshedSite
	}
	if balance := convertedBalance(site); balance != nil && *balance < rule.BalanceThreshold {
		rule.ConsecutiveFailures = 0
		changed, changeErr := disableOnTransition()
		if changeErr != nil {
			return finish(StatusBalancePaused, false, fmt.Sprintf("余额 %.2f 低于阈值 %.2f，停用失败：%v", *balance, rule.BalanceThreshold, changeErr), nil, "")
		}
		if !changed {
			return finish(StatusBalancePaused, false, fmt.Sprintf("余额 %.2f 低于阈值 %.2f，保持自动停止", *balance, rule.BalanceThreshold), nil, "")
		}
		return finish(StatusBalancePaused, false, fmt.Sprintf("余额 %.2f 低于阈值 %.2f，已自动停止", *balance, rule.BalanceThreshold), nil, "")
	}

	testModel, _ := effectiveTestOptions(rule, *conn, nil, testModelConfig)
	if testModel == "" {
		return finish(StatusUnsupported, false, "当前分组未配置状态参考模型", nil, "")
	}
	passive, found := upstream.ModelHealth{}, false
	if s.health != nil {
		passive, found = s.health.MatchConfigured(ctx, site.ID, conn.UpstreamGroupID, conn.UpstreamGroupName, testModel)
	}
	if !found {
		rule.ConsecutiveFailures = 0
		return finish(StatusUnknown, false, "上游未提供该模型的有效状态", nil, testModel)
	}
	testResult := AccountTestResult{Success: passive.Status == StatusHealthy, Model: testModel, Message: "上游已报告模型状态"}
	if passive.LatencyMS != nil {
		testResult.LatencyMS = *passive.LatencyMS
	}
	if !testResult.Success {
		message := testResult.Message
		if isMonitorDispatchPaused(previousStatus) {
			rule.ConsecutiveFailures = 0
			return finish(previousStatus, false, message+"；保持自动停止", nil, testResult.Model)
		}
		rule.ConsecutiveFailures++
		if rule.ConsecutiveFailures >= rule.FailureThreshold {
			changed, changeErr := disableOnTransition()
			if changeErr != nil {
				return finish(StatusFailed, false, message+"；自动停止失败："+changeErr.Error(), nil, testResult.Model)
			}
			rule.ConsecutiveFailures = 0
			if !changed {
				return finish(StatusAutoPaused, false, fmt.Sprintf("%s；连续失败达到 %d 次，保持自动停止", message, rule.FailureThreshold), nil, testResult.Model)
			}
			return finish(StatusAutoPaused, false, fmt.Sprintf("%s；连续失败达到 %d 次，已自动停止", message, rule.FailureThreshold), nil, testResult.Model)
		}
		return finish(StatusFailed, false, message, nil, testResult.Model)
	}

	latency := testResult.LatencyMS
	// A takeover deliberately disables dispatch until one successful check. The
	// managed flag distinguishes that temporary gate from a user's explicit
	// dispatch stop, which must remain authoritative.
	shouldRestore := rule.LastStatus == StatusAutoPaused || rule.LastStatus == StatusBalancePaused
	if rule.AutoEnableBlocked && rule.SchedulableManaged {
		shouldRestore = true
		rule.AutoEnableBlocked = false
	}
	if shouldRestore && !rule.AutoEnableBlocked {
		if err := setSchedulableOnTransition(true); err != nil {
			return finish(StatusFailed, false, "检测已恢复，但自动启用失败："+err.Error(), &latency, testResult.Model)
		}
	}
	rule.ConsecutiveFailures = 0
	message := strings.TrimSpace(testResult.Message)
	if message == "" {
		message = "账号测试通过"
	}
	return finish(StatusHealthy, true, message, &latency, testResult.Model)
}

func (s *Service) applyRateRuleAfterCheck(ctx context.Context, userID, adminAccountID string) {
	rule, err := s.ensureRateRule(ctx, userID, adminAccountID)
	if err != nil || !rule.Enabled || !rule.AutoApplyOnCheck {
		return
	}
	if _, err := s.applyRateRuleForWorkspace(ctx, userID, adminAccountID, "check"); err != nil {
		log.Printf("[channel-monitor] apply rate rule after check failed user_id=%s admin_account_id=%s err=%v", userID, adminAccountID, err)
	}
}

func (s *Service) requireRule(ctx context.Context, id, userID, adminAccountID string) (Rule, error) {
	rule, err := s.store.GetRule(ctx, strings.TrimSpace(id))
	if err != nil {
		return Rule{}, err
	}
	if rule == nil || rule.UserID != userID || rule.AdminAccountID != adminAccountID {
		return Rule{}, requestError("admin.channelMonitor.errors.notFound")
	}
	return *rule, nil
}

func (s *Service) currentAdminAccountID(ctx context.Context, userID string) (string, error) {
	if aid, ok := ctx.Value(readWorkspaceKey{}).(string); ok {
		return aid, nil
	}
	if s.accounts == nil {
		return "", requestError("admin.adminAccounts.errors.noCurrentAccount")
	}
	return s.accounts.RequireCurrentID(ctx, userID)
}

type cachedGroupState struct {
	state   *my_sites.State
	expires time.Time
}

func (s *Service) invalidateGroupCache(userID, adminID string) {
	s.groupCacheMu.Lock()
	delete(s.groupCache, workspaceKey(userID, adminID))
	s.groupCacheMu.Unlock()
}
func (s *Service) summaryState(ctx context.Context, userID, adminAccountID string) *my_sites.State {
	key := workspaceKey(userID, adminAccountID)
	s.groupCacheMu.Lock()
	cached, ok := s.groupCache[key]
	s.groupCacheMu.Unlock()
	if ok && time.Now().Before(cached.expires) {
		return cached.state
	}
	value, err, _ := s.groupLoads.Do(key, func() (any, error) {
		s.groupCacheMu.Lock()
		cached, ok := s.groupCache[key]
		s.groupCacheMu.Unlock()
		if ok && time.Now().Before(cached.expires) {
			return cached.state, nil
		}
		var state *my_sites.State
		var err error
		if s.groupStates != nil {
			state, err = s.groupStates.RefreshOwnGroups(ctx, userID, adminAccountID)
		} else {
			state, err = s.workspaceState(ctx, userID, adminAccountID)
		}
		if err != nil {
			return nil, err
		}
		s.groupCacheMu.Lock()
		if s.groupCache == nil {
			s.groupCache = map[string]cachedGroupState{}
		}
		s.groupCache[key] = cachedGroupState{state: state, expires: time.Now().Add(15 * time.Second)}
		s.groupCacheMu.Unlock()
		return state, nil
	})
	if err == nil {
		state, _ := value.(*my_sites.State)
		return state
	}
	state, _ := s.states.Get(ctx, userID, adminAccountID)
	return state
}

func (s *Service) workspaceState(ctx context.Context, userID, adminAccountID string) (*my_sites.State, error) {
	state, err := s.states.Get(ctx, userID, adminAccountID)
	if err != nil {
		return nil, err
	}
	if s.sessions == nil {
		return state, nil
	}
	session, err := s.sessions.RequireSession(ctx, userID, adminAccountID)
	if err != nil {
		return state, err
	}
	if state == nil {
		state = &my_sites.State{
			UserID:         userID,
			AdminAccountID: adminAccountID,
			Mappings:       []my_sites.GroupMapping{},
		}
	}
	state.UserID = userID
	state.AdminAccountID = adminAccountID
	state.Session = session
	return state, nil
}

func (s *Service) channelStatus(ctx context.Context, conn my_sites.RealConnection, rule Rule, state *my_sites.State, accounts map[string]AdminAccountStatus, config TestModelConfig) ChannelStatus {
	return s.channelStatusView(ctx, conn, rule, state, accounts, config, channelViewContext{})
}
func (s *Service) channelStatusView(ctx context.Context, conn my_sites.RealConnection, rule Rule, state *my_sites.State, accountsByID map[string]AdminAccountStatus, testModelConfig TestModelConfig, view channelViewContext) ChannelStatus {
	preferredGroupID, recentByRule := view.groupID, view.recent
	effectiveOptions := effectiveTestOptionsForGroup(rule, conn, state, testModelConfig, preferredGroupID)
	effectiveTestModelID, testModelSource := effectiveOptions.ModelID, effectiveOptions.Source
	row := ChannelStatus{
		RuleID:                      rule.ID,
		ConnectionID:                conn.ID,
		Enabled:                     rule.Enabled,
		ManualPaused:                rule.ManualPaused,
		ActiveCheckEnabled:          rule.ActiveCheckEnabled,
		SchedulableManaged:          rule.SchedulableManaged,
		SchedulableConflict:         rule.SchedulableConflict,
		AutoEnableBlocked:           rule.AutoEnableBlocked,
		PriorityManaged:             rule.PriorityManaged,
		PriorityConflict:            rule.PriorityConflict,
		TakeoverAvailable:           rule.SchedulableConflict || rule.PriorityConflict,
		UpstreamMultiplierOverride:  rule.UpstreamMultiplierOverride,
		AllowWhenUpstreamRateGteOwn: rule.AllowWhenUpstreamRateGteOwn,
		Status:                      normalizedStatus(rule.LastStatus),
		UpstreamGroupID:             conn.UpstreamGroupID,
		UpstreamGroupName:           conn.UpstreamGroupName,
		GroupType:                   conn.GroupType,
		AdminAccountID:              conn.AdminAccountID,
		AdminAccountName:            conn.AdminAccountName,
		OwnGroups:                   ownGroupsForConnection(state, conn),
		OwnGroupIDs:                 append([]string(nil), conn.OwnGroupIDs...),
		CheckIntervalMinutes:        rule.CheckIntervalMinutes,
		FailureThreshold:            rule.FailureThreshold,
		BalanceThreshold:            rule.BalanceThreshold,
		ConsecutiveFailures:         rule.ConsecutiveFailures,
		LastMessage:                 rule.LastMessage,
		LastLatencyMS:               rule.LastLatencyMS,
		LastCheckedAt:               rule.LastCheckedAt,
		NextCheckAt:                 rule.NextCheckAt,
		TestModelID:                 strings.TrimSpace(rule.TestModelID),
		EffectiveTestModelID:        effectiveTestModelID,
		TestModelSource:             testModelSource,
		Supported:                   state != nil && state.Session.Platform == upstream.PlatformSub2API && strings.TrimSpace(conn.AdminAccountID) != "",
		RecentResults:               []Result{},
	}
	if account, ok := accountsByID[strings.TrimSpace(conn.AdminAccountID)]; ok {
		row.Schedulable = account.Schedulable
		// Reconcile persisted conflict flags with the live remote state so the
		// takeover action remains available after a direct upstream edit.
		if rule.SchedulableManaged && rule.LastAppliedSchedulable != nil && account.Schedulable != nil && *rule.LastAppliedSchedulable != *account.Schedulable {
			row.TakeoverAvailable = true
			row.SchedulableConflict = true
		}
		if rule.PriorityManaged && rule.LastAppliedPriority != nil && account.Priority != nil && *rule.LastAppliedPriority != *account.Priority {
			row.TakeoverAvailable = true
			row.PriorityConflict = true
		}
		if strings.TrimSpace(row.AdminAccountName) == "" {
			row.AdminAccountName = account.Name
		}
	} else {
		row.Supported = false
	}
	if !rule.SchedulableManaged && rule.DesiredSchedulable != nil {
		row.Schedulable = rule.DesiredSchedulable
	}
	if strings.TrimSpace(effectiveTestModelID) == "" {
		row.Status = StatusUnsupported
	}
	site, err := s.monitorSite(ctx, conn.UpstreamSiteID)
	if err == nil && site != nil {
		row.SiteID = site.ID
		row.SiteName = site.Name
		row.SitePlatform = string(site.Platform)
		row.Balance = convertedBalance(site)
	}
	row.CheckSupported = strings.TrimSpace(effectiveTestModelID) != "" && site != nil && strings.TrimSpace(conn.UpstreamKey) != ""
	_, accountExists := accountsByID[strings.TrimSpace(conn.AdminAccountID)]
	row.RepairAvailable = !accountExists && accountsByID != nil && state != nil && state.Session.Platform == upstream.PlatformSub2API && site != nil && site.UserID == rule.UserID && site.AdminAccountID == rule.AdminAccountID && strings.TrimSpace(conn.UpstreamKey) != "" && len(conn.OwnGroupIDs) > 0

	if !row.Supported {
		row.DispatchUnavailableReason = "admin.channelMonitor.errors.accountNotFound"
		if accountsByID == nil {
			row.DispatchUnavailableReason = "admin.channelMonitor.errors.accountsUnavailable"
		}
		if state == nil || state.Session.Platform != upstream.PlatformSub2API || strings.TrimSpace(conn.AdminAccountID) == "" {
			row.DispatchUnavailableReason = "admin.channelMonitor.errors.unsupported"
		}
	}
	row.EffectiveTestMode = effectiveOptions.Mode
	row.GroupStates = []TargetState{}
	if _, ok := s.store.(TargetStore); ok {
		ids := conn.OwnGroupIDs
		if len(ids) == 0 {
			ids = []string{""}
		}
		for _, id := range ids {
			row.GroupStates = append(row.GroupStates, targetFor(rule, conn, id, state, testModelConfig, view.targets))
		}
		if preferredGroupID != "" {
			applyTargetToChannel(&row, targetFor(rule, conn, preferredGroupID, state, testModelConfig, view.targets))
		} else if len(row.GroupStates) > 0 {
			chosen := row.GroupStates[0]
			for _, t := range row.GroupStates {
				if t.Status == StatusHealthy {
					chosen = t
					break
				}
				if t.Status == StatusGenerating {
					chosen = t
				}
			}
			applyTargetToChannel(&row, chosen)
		}
		if rule.ManualPaused {
			row.Status = StatusManualPaused
		}
	}
	results, err := recentByRule[rule.ID], error(nil)
	if recentByRule == nil {
		results, err = s.store.ListRecentResults(ctx, rule.ID, 60)
	}
	if preferredGroupID != "" {
		filtered := []Result{}
		for _, r := range results {
			if r.GroupID == preferredGroupID {
				filtered = append(filtered, r)
			}
		}
		results = filtered
	}
	if err == nil {
		if results != nil {
			row.RecentResults = results
		}
		row.RecentTotal = len(results)
		for _, result := range results {
			if result.Success {
				row.RecentSuccess++
			}
		}
		if row.RecentTotal > 0 {
			row.UptimePercent = float64(row.RecentSuccess) / float64(row.RecentTotal) * 100
		}
	}
	return row
}

func (s *Service) adminAccountsByID(state *my_sites.State) map[string]AdminAccountStatus {
	accountsByID := map[string]AdminAccountStatus{}
	if state == nil || state.Session.Platform != upstream.PlatformSub2API {
		return accountsByID
	}
	key := workspaceKey(state.UserID, state.AdminAccountID)
	s.accountCacheMu.Lock()
	if cached, ok := s.accountCache[key]; ok && time.Now().Before(cached.expiresAt) {
		copy := make(map[string]AdminAccountStatus, len(cached.accounts))
		for id, account := range cached.accounts {
			copy[id] = account
		}
		s.accountCacheMu.Unlock()
		return copy
	}
	s.accountCacheMu.Unlock()
	value, err, _ := s.accountLoads.Do(key, func() (any, error) {
		s.accountCacheMu.Lock()
		cached, ok := s.accountCache[key]
		s.accountCacheMu.Unlock()
		if ok && time.Now().Before(cached.expiresAt) {
			return cached.accounts, nil
		}
		accounts, err := s.platform.ListSub2APIAdminAccounts(state.Session)
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			if id := strings.TrimSpace(account.ID); id != "" {
				accountsByID[id] = account
			}
		}
		s.accountCacheMu.Lock()
		s.accountCache[key] = cachedAdminAccounts{expiresAt: time.Now().Add(15 * time.Second), accounts: accountsByID}
		s.accountCacheMu.Unlock()
		return accountsByID, nil
	})
	if err != nil {
		return nil
	}
	return value.(map[string]AdminAccountStatus)
}

func (s *Service) ensureRateRule(ctx context.Context, userID, adminAccountID string) (RateRule, error) {
	rule, err := s.store.GetRateRule(ctx, userID, adminAccountID)
	if err != nil {
		return RateRule{}, err
	}
	if rule != nil {
		return *rule, nil
	}
	defaultRule := DefaultRateRule(userID, adminAccountID)
	if err := s.store.SaveRateRule(ctx, defaultRule); err != nil {
		return RateRule{}, err
	}
	return defaultRule, nil
}

func (s *Service) ensureTestModelConfig(ctx context.Context, userID, adminAccountID string) (TestModelConfig, error) {
	config, err := s.store.GetTestModelConfig(ctx, userID, adminAccountID)
	if err != nil {
		return TestModelConfig{}, err
	}
	if config != nil {
		config.StatusSource = upstreamStatusSource
		config.OpenAIModelID = defaultIfBlank(config.OpenAIModelID, DefaultOpenAITestModel)
		config.AnthropicModelID = defaultIfBlank(config.AnthropicModelID, DefaultAnthropicTestModel)
		config.GrokModelID = defaultIfBlank(config.GrokModelID, DefaultGrokTestModel)
		config.GroupModels, _ = normalizeGroupModelConfigs(config.GroupModels)
		config.BalanceRefreshIntervalMinutes = clampInt(config.BalanceRefreshIntervalMinutes, 1, 24*60)
		return *config, nil
	}
	defaultConfig := DefaultTestModelConfig(userID, adminAccountID)
	if err := s.store.SaveTestModelConfig(ctx, defaultConfig); err != nil {
		return TestModelConfig{}, err
	}
	return defaultConfig, nil
}

func (s *Service) rateRuleContext(ctx context.Context, userID, adminAccountID string, requireSession bool) ([]my_sites.RealConnection, map[string]Rule, *my_sites.State, map[string]AdminAccountStatus, error) {
	connections, err := s.conns.ListRealConnections(ctx, userID, adminAccountID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	rulesByConnection := make(map[string]Rule, len(connections))
	for _, conn := range connections {
		rule, err := s.store.EnsureRuleForConnection(ctx, userID, adminAccountID, conn)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		rulesByConnection[conn.ID] = rule
	}
	state, err := s.workspaceState(ctx, userID, adminAccountID)
	if err != nil {
		if requireSession {
			return nil, nil, nil, nil, err
		}
		log.Printf("[channel-monitor] rate rule context using stale state user_id=%s admin_account_id=%s err=%v", userID, adminAccountID, err)
		state, _ = s.states.Get(ctx, userID, adminAccountID)
	}
	return connections, rulesByConnection, state, s.adminAccountsByID(state), nil
}

func (s *Service) buildRatePlan(ctx context.Context, connections []my_sites.RealConnection, rulesByConnection map[string]Rule, state *my_sites.State, accountsByID map[string]AdminAccountStatus, rateRule RateRule) ([]RatePlanRow, RateApplySummary) {
	rows := make([]RatePlanRow, 0, len(connections))
	for _, conn := range connections {
		monitorRule := rulesByConnection[conn.ID]
		account, accountExists := accountsByID[strings.TrimSpace(conn.AdminAccountID)]
		row := s.buildRatePlanRow(ctx, conn, monitorRule, state, account, rateRule)
		if !accountExists {
			row.Supported = false
			row.RateGateStatus = RateGateSkipped
			row.SuggestedSchedulable = false
			row.RateGateMessage = "远端账号不存在或已删除，已跳过自动调度"
			if accountsByID == nil {
				row.RateGateMessage = "远端账号列表读取失败，请刷新或重新登录工作区后重试"
			}
		}
		if monitorRule.AutoEnableBlocked && row.SuggestedSchedulable {
			row.SuggestedSchedulable = false
			row.RateGateMessage = "已同步接管，自动开启调度保持关闭"
		}
		rows = append(rows, row)
	}
	// The cached page, preview, automatic rate rule and membership jobs must all
	// use the same account ranking; a global rank would show a false mismatch.
	byConnection := map[string]*int{}
	seenGroups := map[string]bool{}
	for _, c := range connections {
		for _, g := range c.OwnGroupIDs {
			if seenGroups[g] {
				continue
			}
			seenGroups[g] = true
			for _, row := range priorityPlanForGroup(rows, connections, g) {
				byConnection[row.ConnectionID] = row.SuggestedPriority
			}
		}
	}
	for i := range rows {
		rows[i].SuggestedPriority = byConnection[rows[i].ConnectionID]
	}
	summary := summarizeRatePlan(rows)
	return rows, summary
}

func (s *Service) buildRatePlanRow(ctx context.Context, conn my_sites.RealConnection, rule Rule, state *my_sites.State, account AdminAccountStatus, rateRule RateRule) RatePlanRow {
	ownGroups := ownGroupsForConnection(state, conn)
	row := RatePlanRow{
		RuleID:                rule.ID,
		ConnectionID:          conn.ID,
		AdminAccountID:        conn.AdminAccountID,
		AdminAccountName:      firstNonBlank(conn.AdminAccountName, account.Name),
		SiteID:                conn.UpstreamSiteID,
		UpstreamGroupName:     conn.UpstreamGroupName,
		OwnGroups:             ownGroups,
		AccountRateMultiplier: account.RateMultiplier,
		AccountPriority:       account.Priority,
		CurrentPriority:       account.Priority,
		CurrentSchedulable:    account.Schedulable,
		Supported:             state != nil && state.Session.Platform == upstream.PlatformSub2API && strings.TrimSpace(conn.AdminAccountID) != "" && account.Schedulable != nil,
		SuggestedSchedulable:  true,
	}
	if !rule.SchedulableManaged && rule.DesiredSchedulable != nil {
		row.CurrentSchedulable = rule.DesiredSchedulable
	}
	site, err := s.monitorSite(ctx, conn.UpstreamSiteID)
	if err == nil && site != nil {
		row.SiteName = site.Name
		row.UpstreamMultiplier = upstreamGroupMultiplier(site, conn)
		row.UpstreamEffectiveMultiplier = effectiveMultiplier(row.UpstreamMultiplier, site.RechargeRate)
	}
	if rule.UpstreamMultiplierOverride != nil {
		value := *rule.UpstreamMultiplierOverride
		row.UpstreamMultiplierOverride = &value
		row.UpstreamMultiplier = &value
		row.UpstreamEffectiveMultiplier = &value
	}
	row.AllowWhenUpstreamRateGteOwn = rule.AllowWhenUpstreamRateGteOwn
	if row.UpstreamEffectiveMultiplier == nil && account.RateMultiplier != nil {
		row.UpstreamEffectiveMultiplier = account.RateMultiplier
	}
	if row.UpstreamMultiplier == nil && account.RateMultiplier != nil {
		row.UpstreamMultiplier = account.RateMultiplier
	}
	if !row.Supported {
		row.RateGateStatus = RateGateSkipped
		row.SuggestedSchedulable = false
		row.RateGateMessage = "当前平台暂不支持倍率规则"
		return row
	}
	if shouldProtectPausedRule(rule) {
		row.RateGateStatus = RateGateSkipped
		row.SuggestedSchedulable = false
		row.RateGateMessage = "当前渠道处于故障、余额或手动停用状态，倍率规则不自动开启"
		return row
	}
	if len(ownGroups) == 0 {
		row.RateGateStatus = RateGateMissing
		row.SuggestedSchedulable = !rateRule.StopWhenMissingRate
		row.RateGateMessage = "缺少自有分组"
		return row
	}
	if row.UpstreamEffectiveMultiplier == nil {
		row.RateGateStatus = RateGateMissing
		row.SuggestedSchedulable = !rateRule.StopWhenMissingRate
		row.RateGateMessage = "缺少上游实际倍率"
		return row
	}

	ownRateByName := ownGroupRateByName(state)
	blocked := false
	missingOwnRate := false
	var minOwn *float64
	for _, groupName := range ownGroups {
		ownRate := ownRateByName[groupName]
		decision := RateGroupDecision{GroupName: groupName, OwnMultiplier: ownRate}
		if ownRate == nil {
			missingOwnRate = true
			decision.Message = "缺少自有分组倍率"
		} else {
			if minOwn == nil || *ownRate < *minOwn {
				value := *ownRate
				minOwn = &value
			}
			decision.Allowed = rule.AllowWhenUpstreamRateGteOwn || *row.UpstreamEffectiveMultiplier < *ownRate
			if decision.Allowed {
				if rule.AllowWhenUpstreamRateGteOwn {
					decision.Message = "已允许上游倍率大于或等于自有分组倍率"
				} else {
					decision.Message = "上游倍率低于自有分组倍率"
				}
			} else {
				blocked = true
				decision.Message = "上游倍率大于或等于自有分组倍率"
			}
		}
		row.GroupDecisions = append(row.GroupDecisions, decision)
	}
	row.OwnGroupMultiplier = minOwn
	row.AllowWhenUpstreamRateGteOwn = rule.AllowWhenUpstreamRateGteOwn
	if blocked {
		row.RateGateStatus = RateGateBlocked
		row.SuggestedSchedulable = false
		row.RateGateMessage = "上游实际倍率大于或等于命中分组倍率，建议停用"
		return row
	}
	if missingOwnRate {
		row.RateGateStatus = RateGateMissing
		row.SuggestedSchedulable = !rateRule.StopWhenMissingRate
		row.RateGateMessage = "缺少部分自有分组倍率"
		return row
	}
	row.RateGateStatus = RateGateAllowed
	row.SuggestedSchedulable = true
	row.RateGateMessage = "上游实际倍率低于自有分组倍率，允许调用"
	if rule.AllowWhenUpstreamRateGteOwn {
		row.RateGateMessage = "已允许上游倍率大于或等于自有分组倍率；仍受检测、余额和手动停用限制"
	}
	return row
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == strings.TrimSpace(target) {
			return true
		}
	}
	return false
}

func assignRecommendedPriorities(rows []RatePlanRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i], rows[j]
		leftOK := left.RateGateStatus == RateGateAllowed && left.UpstreamEffectiveMultiplier != nil
		rightOK := right.RateGateStatus == RateGateAllowed && right.UpstreamEffectiveMultiplier != nil
		if leftOK != rightOK {
			return leftOK
		}
		if leftOK && rightOK && !ratesEqual(*left.UpstreamEffectiveMultiplier, *right.UpstreamEffectiveMultiplier) {
			return *left.UpstreamEffectiveMultiplier < *right.UpstreamEffectiveMultiplier
		}
		return left.AdminAccountName < right.AdminAccountName
	})
	priority := upstream.ForwardingPriorityStart - 1
	var lastRate *float64
	for i := range rows {
		if rows[i].RateGateStatus != RateGateAllowed || rows[i].UpstreamEffectiveMultiplier == nil {
			continue
		}
		if lastRate == nil || !ratesEqual(*rows[i].UpstreamEffectiveMultiplier, *lastRate) {
			priority++
			value := *rows[i].UpstreamEffectiveMultiplier
			lastRate = &value
		}
		priorityValue := priority
		rows[i].SuggestedPriority = &priorityValue
	}
}

func summarizeRatePlan(rows []RatePlanRow) RateApplySummary {
	var summary RateApplySummary
	for _, row := range rows {
		summary.Total++
		switch row.RateGateStatus {
		case RateGateAllowed:
			summary.Allowed++
		case RateGateBlocked:
			summary.Blocked++
		case RateGateMissing:
			summary.Missing++
		case RateGateSkipped:
			summary.Skipped++
		}
		if row.CurrentSchedulable == nil || *row.CurrentSchedulable != row.SuggestedSchedulable {
			if row.SuggestedSchedulable {
				summary.WouldEnable++
			} else {
				summary.WouldDisable++
			}
		}
		if row.SuggestedPriority != nil && (row.CurrentPriority == nil || *row.CurrentPriority != *row.SuggestedPriority) {
			summary.PriorityChanges++
		}
	}
	return summary
}

func applyRatePlanToChannel(channel *ChannelStatus, row RatePlanRow) {
	channel.AccountRateMultiplier = row.AccountRateMultiplier
	channel.AccountPriority = row.AccountPriority
	channel.UpstreamMultiplier = row.UpstreamMultiplier
	channel.UpstreamEffectiveMultiplier = row.UpstreamEffectiveMultiplier
	channel.UpstreamMultiplierOverride = row.UpstreamMultiplierOverride
	channel.AllowWhenUpstreamRateGteOwn = row.AllowWhenUpstreamRateGteOwn
	channel.OwnGroupMultiplier = row.OwnGroupMultiplier
	channel.RecommendedPriority = row.SuggestedPriority
	channel.RateGateStatus = row.RateGateStatus
	channel.RateGateMessage = row.RateGateMessage
}

func ownGroupRateByName(state *my_sites.State) map[string]*float64 {
	rates := map[string]*float64{}
	if state == nil {
		return rates
	}
	for _, group := range state.OwnGroups {
		name := strings.TrimSpace(group.Name)
		if name == "" {
			continue
		}
		value := group.Multiplier
		rates[name] = &value
	}
	return rates
}

func upstreamGroupMultiplier(site *upstream.Site, conn my_sites.RealConnection) *float64 {
	if site == nil {
		return nil
	}
	for _, group := range site.Metrics.Groups {
		if strings.TrimSpace(group.ID) == strings.TrimSpace(conn.UpstreamGroupID) || strings.TrimSpace(group.Name) == strings.TrimSpace(conn.UpstreamGroupName) {
			if group.Multiplier == nil {
				return nil
			}
			value := *group.Multiplier
			return &value
		}
	}
	return nil
}

func effectiveMultiplier(multiplier *float64, rechargeRate float64) *float64 {
	if multiplier == nil {
		return nil
	}
	value := *multiplier
	if rechargeRate > 0 {
		value *= rechargeRate
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func (s *Service) refreshSiteBalanceIfStale(ctx context.Context, site *upstream.Site, intervalMinutes int) (*upstream.Site, error) {
	if site == nil || s.upstreams == nil {
		return site, nil
	}
	intervalMinutes = clampInt(intervalMinutes, 1, 24*60)
	if !isSiteBalanceStale(site, intervalMinutes) {
		return site, nil
	}
	value, err, _ := s.balanceRefreshes.Do(site.ID, func() (any, error) {
		current, currentErr := s.upstreams.GetSite(ctx, site.ID)
		if currentErr != nil {
			return nil, currentErr
		}
		if current != nil && !isSiteBalanceStale(current, intervalMinutes) {
			return current, nil
		}
		return s.upstreams.RefreshSite(ctx, site.ID)
	})
	if err != nil || value == nil {
		return nil, err
	}
	refreshed, ok := value.(*upstream.Site)
	if !ok {
		return nil, fmt.Errorf("unexpected refreshed site type %T", value)
	}
	return refreshed, nil
}

func isSiteBalanceStale(site *upstream.Site, intervalMinutes int) bool {
	if site == nil || site.LastSyncedAt == nil {
		return true
	}
	lastSynced := time.UnixMilli(*site.LastSyncedAt)
	if lastSynced.After(time.Now()) {
		return false
	}
	return time.Since(lastSynced) >= time.Duration(clampInt(intervalMinutes, 1, 24*60))*time.Minute
}

func shouldProtectPausedRule(rule Rule) bool {
	if rule.ManualPaused {
		return true
	}
	switch rule.LastStatus {
	case StatusFailed, StatusAutoPaused, StatusBalancePaused, StatusManualPaused, StatusUnsupported:
		return true
	default:
		return false
	}
}

func ratesEqual(left, right float64) bool {
	return math.Abs(left-right) < 1e-9
}

func isMonitorDispatchPaused(status string) bool {
	return status == StatusAutoPaused || status == StatusBalancePaused
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func defaultIfBlank(value, fallback string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

func testModelForGroupType(groupType string, config TestModelConfig) string {
	switch strings.ToLower(strings.TrimSpace(groupType)) {
	case "openai":
		return defaultIfBlank(config.OpenAIModelID, DefaultOpenAITestModel)
	case "anthropic", "claude":
		return defaultIfBlank(config.AnthropicModelID, DefaultAnthropicTestModel)
	case "grok", "xai":
		return defaultIfBlank(config.GrokModelID, DefaultGrokTestModel)
	default:
		return ""
	}
}

func effectiveTestModel(rule Rule, conn my_sites.RealConnection, state *my_sites.State, config TestModelConfig) (string, string) {
	options := effectiveTestOptionsForGroup(rule, conn, state, config, "")
	return options.ModelID, options.Source
}

type effectiveTestConfig struct {
	ModelID     string
	Mode        string
	Prompt      string
	Size        string
	Seconds     int
	Source      string
	Adapter     string
	PresetModel string
}

func effectiveTestOptions(rule Rule, conn my_sites.RealConnection, state *my_sites.State, config TestModelConfig) (string, AccountTestOptions) {
	options := effectiveTestOptionsForGroup(rule, conn, state, config, "")
	return options.ModelID, options.options()
}

func effectiveTestOptionsForGroup(rule Rule, conn my_sites.RealConnection, state *my_sites.State, config TestModelConfig, preferredGroupID string) effectiveTestConfig {
	if modelID := strings.TrimSpace(rule.TestModelID); modelID != "" {
		baseRule := rule
		baseRule.TestModelID = ""
		base := effectiveTestOptionsForGroup(baseRule, conn, state, config, preferredGroupID)
		base.ModelID = modelID
		// An explicit model keeps its own known media preset rather than sending
		// an image to the inherited text protocol (or retaining another preset).
		if cap, ok := media.ModelPreset(modelID); ok {
			if base.Mode != cap.MediaType {
				base.Adapter = ""
				base.Size = ""
				base.Seconds = 0
			}
			base.Mode = cap.MediaType
			base.PresetModel = modelID
		} else if strings.HasPrefix(strings.ToLower(modelID), "gpt-image-") || strings.HasPrefix(strings.ToLower(modelID), "gemini-") && strings.Contains(strings.ToLower(modelID), "image") {
			if base.Mode != "image" {
				base.Adapter = ""
				base.Size = ""
				base.Seconds = 0
			}
			base.Mode = "image"
			base.PresetModel = ""
		}
		base.Source = "custom"
		return base
	}
	groupIDs := append([]string(nil), conn.OwnGroupIDs...)
	if strings.TrimSpace(preferredGroupID) != "" {
		groupIDs = []string{preferredGroupID}
	}
	seen := map[string]bool{}
	for _, ownGroupID := range groupIDs {
		groupID := strings.TrimSpace(ownGroupID)
		if groupID == "" || seen[groupID] {
			continue
		}
		seen[groupID] = true
		for _, groupModel := range config.GroupModels {
			if strings.TrimSpace(groupModel.GroupID) == groupID && strings.TrimSpace(groupModel.ModelID) != "" {
				mode := strings.ToLower(strings.TrimSpace(groupModel.Mode))
				if mode == "" {
					mode = "text"
				}
				return effectiveTestConfig{ModelID: strings.TrimSpace(groupModel.ModelID), Mode: mode, Prompt: strings.TrimSpace(groupModel.Prompt), Size: strings.TrimSpace(groupModel.Size), Seconds: groupModel.Seconds, Source: "group", Adapter: groupModel.Adapter, PresetModel: groupModel.PresetModel}
			}
		}
	}
	platform := conn.GroupType
	if state != nil && preferredGroupID != "" {
		for _, group := range state.OwnGroups {
			if group.ID == preferredGroupID && group.Platform != "" {
				platform = group.Platform
				break
			}
		}
	}
	modelID := testModelForGroupType(platform, config)
	if modelID == "" {
		return effectiveTestConfig{Source: "unsupported"}
	}
	return effectiveTestConfig{ModelID: modelID, Mode: "text", Source: "global"}
}

func normalizeGroupModelConfigs(configs []TestModelGroupConfig) ([]TestModelGroupConfig, error) {
	result := make([]TestModelGroupConfig, 0, len(configs))
	seen := make(map[string]struct{}, len(configs))
	for _, config := range configs {
		groupID := strings.TrimSpace(config.GroupID)
		modelID := strings.TrimSpace(config.ModelID)
		if groupID == "" || modelID == "" {
			return nil, requestError("admin.channelMonitor.errors.request")
		}
		key := groupID + "|" + modelID + "|" + normalizeTestMode(config.Mode) + "|" + config.Adapter
		if _, exists := seen[key]; exists {
			return nil, requestError("admin.channelMonitor.errors.request")
		}
		rawMode := strings.ToLower(strings.TrimSpace(config.Mode))
		if rawMode != "" && rawMode != "text" && rawMode != "connection" && rawMode != "image" && rawMode != "video" && rawMode != "audio" {
			return nil, requestError("admin.channelMonitor.errors.request")
		}
		if rawMode == "image" || rawMode == "video" || rawMode == "audio" {
			if _, _, err := media.Resolve(media.Options{Model: modelID, Mode: rawMode, Prompt: config.Prompt, Size: config.Size, Seconds: config.Seconds, Adapter: config.Adapter, PresetModel: config.PresetModel}); err != nil {
				return nil, requestError("admin.channelMonitor.errors.mediaConfig")
			}
		}
		seen[key] = struct{}{}
		result = append(result, TestModelGroupConfig{
			GroupID:         groupID,
			IntervalMinutes: config.IntervalMinutes,
			GroupName:       strings.TrimSpace(config.GroupName),
			ModelID:         modelID,
			Mode:            normalizeTestMode(config.Mode),
			Prompt:          strings.TrimSpace(config.Prompt),
			Size:            strings.TrimSpace(config.Size),
			Seconds:         clampInt(config.Seconds, 0, 120),
			Adapter:         strings.TrimSpace(config.Adapter),
			PresetModel:     strings.TrimSpace(config.PresetModel),
		})
	}
	return result, nil
}

func normalizeTestMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "image", "video", "audio", "connection":
		return strings.ToLower(strings.TrimSpace(mode))
	default:
		return "text"
	}
}

func convertedBalance(site *upstream.Site) *float64 {
	if site == nil || site.Metrics.Balance.Value == nil || site.RechargeRate <= 0 {
		return nil
	}
	value := *site.Metrics.Balance.Value * site.RechargeRate
	return &value
}

func ownGroupsForConnection(state *my_sites.State, conn my_sites.RealConnection) []string {
	if state == nil {
		return append([]string(nil), conn.OwnGroupIDs...)
	}
	authoritativeGroups := state.OwnGroups != nil
	validNames := make(map[string]struct{}, len(state.OwnGroups))
	idToName := make(map[string]string, len(state.OwnGroups))
	for _, group := range state.OwnGroups {
		name := strings.TrimSpace(group.Name)
		if name == "" {
			continue
		}
		validNames[name] = struct{}{}
		if id := strings.TrimSpace(group.ID); id != "" {
			idToName[id] = name
		}
	}
	groups := make([]string, 0)
	seen := map[string]struct{}{}
	appendGroup := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if authoritativeGroups {
			if _, exists := validNames[name]; !exists {
				return
			}
		}
		if _, exists := seen[name]; exists {
			return
		}
		seen[name] = struct{}{}
		groups = append(groups, name)
	}
	target := my_sites.UpstreamGroupRef{SiteID: conn.UpstreamSiteID, GroupName: conn.UpstreamGroupName}
	for _, mapping := range state.Mappings {
		for _, candidate := range mapping.UpstreamTargets {
			if candidate == target {
				appendGroup(mapping.OwnGroup)
				break
			}
		}
	}
	if len(groups) > 0 {
		return groups
	}
	if authoritativeGroups {
		for _, ownGroupID := range conn.OwnGroupIDs {
			if name, exists := idToName[strings.TrimSpace(ownGroupID)]; exists {
				appendGroup(name)
				continue
			}
			appendGroup(ownGroupID)
		}
		return groups
	}
	return append([]string(nil), conn.OwnGroupIDs...)
}

func applyStats(stats *SummaryStats, row ChannelStatus) {
	stats.Total++
	if isAvailable(row) {
		stats.Available++
	}
	if !row.Enabled {
		stats.MonitorPaused++
	}
	if row.Schedulable != nil && !*row.Schedulable {
		stats.DispatchPaused++
	}
	switch row.Status {
	case StatusFailed, StatusAutoPaused:
		stats.Failed++
	case StatusBalancePaused:
		stats.BalancePaused++
	case StatusManualPaused:
		stats.ManualPaused++
	case StatusUnsupported:
		stats.Unsupported++
	}
}

func isAvailable(row ChannelStatus) bool {
	return row.Enabled && row.Supported && row.Schedulable != nil && *row.Schedulable && !row.ManualPaused && row.Status == StatusHealthy
}

func uniqueRuleIDs(ruleIDs []string) []string {
	seen := map[string]struct{}{}
	unique := make([]string, 0, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		id := strings.TrimSpace(ruleID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	return unique
}

func schedulablePtr(value bool) *bool { return &value }

func cloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	next := *value
	return &next
}

func cloneInt(value *int) *int {
	if value == nil {
		return nil
	}
	next := *value
	return &next
}

func normalizedStatus(status string) string {
	if strings.TrimSpace(status) == "" {
		return StatusUnknown
	}
	return status
}

func statusRank(status string) int {
	switch status {
	case StatusFailed, StatusAutoPaused:
		return 0
	case StatusBalancePaused:
		return 1
	case StatusManualPaused:
		return 2
	case StatusUnsupported:
		return 3
	case StatusHealthy:
		return 4
	default:
		return 5
	}
}

func clampInt(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func newResultID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return hex.EncodeToString([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	}
	return hex.EncodeToString(bytes)
}

type requestError string

func (e requestError) Error() string { return string(e) }

func (s *Service) SetAutomationShadow(v bool) { s.shadowAutomation = v }
