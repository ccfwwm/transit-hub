package channel_monitor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"transithub/backend/internal/modules/my_sites"
	"transithub/backend/internal/modules/upstream"
)

func TestOAuthPriorityThroughSub2API(t *testing.T) {
	s, _ := priorityFixture()
	priority := 50
	writes, reads := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/admin/accounts":
			account := map[string]any{"id": 42, "platform": "openai", "type": "oauth", "group_ids": []int{3, 33, 75, 76}, "priority": priority}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"total": 1, "items": []any{account}}})
		case "PUT /api/v1/admin/accounts/42":
			var body map[string]int
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, map[string]int{"priority": 1}) {
				t.Errorf("expected only priority=1, got %v err=%v", body, err)
			}
			writes++
			priority = body["priority"]
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]int{"id": 42}})
		case "GET /api/v1/admin/accounts/42":
			reads++
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]int{"id": 42, "priority": priority}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.state().Session.BaseURL = server.URL
	s.Service.platform = NewPlatformAdapter(upstream.NewPlatformService(upstream.NewHTTPClient(server.Client())))
	for range 2 {
		if err := s.syncOAuthPriorities(context.Background(), "user-1", "admin-1"); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 1 || reads != 1 {
		t.Fatalf("expected one write and one verification, got %d and %d", writes, reads)
	}
}

func TestOAuthSummaryKeepsSharedMembershipAndUpstreamRanking(t *testing.T) {
	s, _ := priorityFixture()
	s.platform.accounts = append(s.platform.accounts,
		AdminAccountStatus{ID: "10", Platform: "openai", Type: "oauth", GroupIDs: []string{"own-1", " own-2 ", "own-1"}, Priority: intPtr(50), Schedulable: boolPtr(false)},
		AdminAccountStatus{ID: "11", Platform: "openai", Type: "oauth", GroupIDs: []string{"own-2"}, Priority: intPtr(7)},
		AdminAccountStatus{ID: "12", Platform: "openai", Type: "apikey", GroupIDs: []string{"own-1"}, Priority: intPtr(50)},
		AdminAccountStatus{ID: "13", Platform: "claude", Type: "oauth", GroupIDs: []string{"own-1"}, Priority: intPtr(50)},
		AdminAccountStatus{ID: "14", Platform: "openai", Type: "oauth", Priority: intPtr(50)},
		AdminAccountStatus{ID: "15", Platform: "openai", Type: "oauth", GroupIDs: []string{"own-2"}, Priority: intPtr(0)},
	)
	ctx := context.Background()
	summary, err := s.Summary(ctx, "user-1")
	if err != nil || len(summary.OAuthAccounts) != 3 || !needsOAuthPrioritySync(summary.OAuthAccounts) {
		t.Fatalf("unexpected discovery: %+v err=%v", summary.OAuthAccounts, err)
	}
	if len(s.platform.priorityCalls) != 0 {
		t.Fatal("reading the summary changed account priorities")
	}
	shared := oauthAccountsInGroup(summary.OAuthAccounts, "own-1")
	if len(shared) != 1 || !reflect.DeepEqual(shared[0].GroupIDs, []string{"own-1", "own-2"}) || *shared[0].Schedulable {
		t.Fatalf("incorrect shared account: %+v", shared)
	}
	for _, g := range summary.Groups {
		if g.OAuthCount != len(oauthAccountsInGroup(summary.OAuthAccounts, g.GroupID)) {
			t.Fatalf("wrong group count: %+v", g)
		}
	}
	if err := s.syncOAuthPriorities(ctx, "user-1", "admin-1"); err != nil {
		t.Fatal(err)
	}
	result, err := s.ApplyPriorityRule(ctx, "user-1", "own-1", "manual-priority")
	if err != nil || !result.Success {
		t.Fatalf("failed to rank upstreams: %+v err=%v", result, err)
	}
	want := []priorityCall{
		{AccountID: "10", Priority: 1}, {AccountID: "11", Priority: 1}, {AccountID: "15", Priority: 1},
		{AccountID: "456", Priority: 2}, {AccountID: "123", Priority: 3},
	}
	if !reflect.DeepEqual(s.platform.priorityCalls, want) || len(s.platform.schedulableCalls) != 0 {
		t.Fatalf("unexpected priority or dispatch changes: %+v %+v", s.platform.priorityCalls, s.platform.schedulableCalls)
	}
}

type oauthBindingFixture struct{}

func (oauthBindingFixture) SyncMonitorBindings(context.Context, string, string, my_sites.MonitorBindingRequest) (my_sites.MonitorBindingResult, error) {
	return my_sites.MonitorBindingResult{HasOAuth: true, Matched: 1}, nil
}

func TestManualOAuthSyncReportsFailureRetriesAndRespectsLivePriority(t *testing.T) {
	s, _ := priorityFixture()
	s.SetBindingSync(oauthBindingFixture{})
	s.platform.accounts = []AdminAccountStatus{{ID: "10", Platform: "openai", Type: "oauth", GroupIDs: []string{"own-1"}, Priority: intPtr(50)}}
	ctx := context.Background()
	s.Service.platform = failingPriorityPlatform{s.platform}
	if _, err := s.syncMonitoringBindings(ctx, "user-1", "admin-1", my_sites.MonitorBindingRequest{}); err == nil {
		t.Fatal("manual sync reported success after a failed write")
	}
	s.Service.platform = s.platform
	s.SetAutomationShadow(true)
	if err := s.syncOAuthPriorities(ctx, "user-1", "admin-1"); err != nil || len(s.platform.priorityCalls) > 0 {
		t.Fatal("shadow mode updated the account", err)
	}
	s.SetAutomationShadow(false)
	if _, err := s.syncMonitoringBindings(ctx, "user-1", "admin-1", my_sites.MonitorBindingRequest{}); err != nil {
		t.Fatal(err)
	}
	s.adminAccountsByID(s.state())
	for _, priority := range []*int{intPtr(1), nil} {
		s.platform.accounts[0].Priority = priority
		if err := s.syncOAuthPriorities(ctx, "user-1", "admin-1"); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.platform.priorityCalls) != 1 || s.platform.priorityCalls[0].Priority != 1 {
		t.Fatalf("duplicate or stale write: %+v", s.platform.priorityCalls)
	}
}

type blockedOAuthPlatform struct {
	*fakeMonitorPlatform
	started chan struct{}
	release chan struct{}
}

func (p *blockedOAuthPlatform) UpdateSub2APIAdminAccountPriority(session upstream.Session, id string, priority int) error {
	close(p.started)
	<-p.release
	return p.fakeMonitorPlatform.UpdateSub2APIAdminAccountPriority(session, id, priority)
}

func TestConcurrentOAuthSyncSharesOneWrite(t *testing.T) {
	s, _ := priorityFixture()
	s.platform.accounts = []AdminAccountStatus{{ID: "10", Platform: "openai", Type: "oauth", GroupIDs: []string{"own-1", "own-2"}, Priority: intPtr(50)}}
	p := &blockedOAuthPlatform{s.platform, make(chan struct{}), make(chan struct{})}
	s.Service.platform = p
	first := s.startOAuthPrioritySync("user-1", "admin-1")
	select {
	case <-p.started:
	case result := <-first:
		t.Fatal("expected a priority write", result.Err)
	}
	second := s.startOAuthPrioritySync("user-1", "admin-1")
	close(p.release)
	if a, b := <-first, <-second; a.Err != nil || b.Err != nil || !a.Shared || !b.Shared || len(s.platform.priorityCalls) != 1 {
		t.Fatalf("overlapping syncs did not share a write: %+v %+v", a, b)
	}
}
