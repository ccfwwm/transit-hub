package my_sites

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"transithub/backend/internal/modules/jobs"
	"transithub/backend/internal/modules/upstream"
)

func TestManagedBindingName(t *testing.T) {
	rate := 0.150
	for input, want := range map[string]string{
		"https://api.foxrouter.com/v1": "foxrouter", "https://api.Example.co.uk": "example",
		"http://192.0.2.12": "", "http://foo.internal": "", "https://api.食狮.com.cn": "xn--85x722f",
	} {
		if got := bindingSlug(input); got != want {
			t.Errorf("bindingSlug(%s) = %q, want %q", input, got, want)
		}
	}
	if name, err := managedBindingName("foxrouter", " codex · 企业 分组 ", &rate, 6, upstream.PlatformSub2API); err != nil || name != "foxrouter-codex-企业-分组-0.15x-006" {
		t.Fatalf("name = %q, err = %v", name, err)
	}
	name, err := managedBindingName("foxrouter", strings.Repeat("限", 30), &rate, 1000, upstream.PlatformNewAPI)
	if err != nil || len(name) > 50 || !utf8.ValidString(name) || !strings.HasSuffix(name, "-0.15x-1000") {
		t.Fatalf("New API name = %q, err = %v", name, err)
	}
}

func TestForwardingAccountPlatformFollowsDestinationDispatch(t *testing.T) {
	for _, test := range []struct{ source, destination, want string }{
		{"imagevideo", "openai", "openai"},
		{"openai", "deepseek", "deepseek"},
		{"anthropic", "kimi", "kimi"},
		{"imagevideo", "composite", "imagevideo"},
		{"anthropic", "claude", "anthropic"},
		{"openai", "", "openai"},
	} {
		if platform := forwardingAccountPlatform(test.source, test.destination); platform != test.want {
			t.Errorf("%s to %s uses %s, want %s", test.source, test.destination, platform, test.want)
		}
	}
}

func TestManagedSplitResumesAfterAccountMembershipFailure(t *testing.T) {
	for _, platform := range []upstream.Platform{upstream.PlatformSub2API, upstream.PlatformNewAPI} {
		t.Run(string(platform), func(t *testing.T) {
			ctx := context.Background()
			db := securityTestDatabase(t)
			repo := NewRepository(db)
			oldCredential := "fixture-current-key-xyz"
			newCredential := "fixture-successor-key-xyz"
			keyRecords := map[string]map[string]any{"7": {"id": 7, "name": "source-key-name", "key": oldCredential, "group_id": 3}}
			if platform == upstream.PlatformNewAPI {
				keyRecords["7"]["group"] = "3"
				keyRecords["7"]["unlimited_quota"] = true
			}
			accounts := map[string]map[string]any{"1": {
				"id": 1, "name": "source-account-name", "platform": "openai", "type": "apikey", "schedulable": true,
				"group_ids":   []any{float64(8), float64(9)},
				"credentials": map[string]any{"api_key": oldCredential, "base_url": "https://fixture.example", "pool_mode": true},
			}}
			keyCreates, accountCreates := 0, 0
			failSwitch := true
			const restrictedKey = "abcd123456789012wxyz"
			restrictKeyReveal := false
			keyChecks, revealCalls, reuseWrites := 0, 0, 0
			apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				keyChecks++
				if r.URL.Path != "/gateway/v1/models" || r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" {
					t.Error("Key verification must use the configured API route and Key alone")
				}
				expected := "manual-fixture-value-1234"
				if platform == upstream.PlatformNewAPI {
					expected = "sk-" + restrictedKey
				}
				if r.Header.Get("Authorization") != "Bearer "+expected {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
			}))
			defer apiServer.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				path := r.URL.Path
				send := func(value any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": value}) }
				read := func() map[string]any { var b map[string]any; _ = json.NewDecoder(r.Body).Decode(&b); return b }
				list := func(source map[string]map[string]any) {
					items := []any{}
					for _, value := range source {
						items = append(items, value)
					}
					send(map[string]any{"items": items, "total": len(items)})
				}
				switch {
				case path == "/api/v1/auth/me":
					send(map[string]any{"role": "admin"})
				case path == "/api/v1/admin/groups/all":
					send([]any{
						map[string]any{"id": 8, "name": "Pro"},
						map[string]any{"id": 9, "name": "Ultra"},
						map[string]any{"id": 10, "name": "Enterprise"},
						map[string]any{"id": 11, "name": "Team"},
						map[string]any{"id": 12, "name": "Stable"},
						map[string]any{"id": 13, "name": "Existing"},
						map[string]any{"id": 14, "name": "Other"},
						map[string]any{"id": 15, "name": "Remote", "platform": "openai"},
						map[string]any{"id": 16, "name": "Shared", "platform": "openai"},
						map[string]any{"id": 17, "name": "Disabled", "status": "inactive"},
						map[string]any{"id": 18, "name": "OtherPlatform", "platform": "anthropic"},
						map[string]any{"id": 19, "name": "Shared2", "platform": "composite"},
					})
				case path == "/api/v1/keys" || path == "/api/token/":
					switch r.Method {
					case "GET":
						list(keyRecords)
					case "POST":
						record := read()
						id := 14 + keyCreates
						record["id"] = id
						record["key"] = newCredential + strconv.Itoa(id)
						if restrictKeyReveal {
							record["key"] = "abcd**********wxyz"
						}
						keyRecords[strconv.Itoa(id)] = record
						keyCreates++
						send(record)
					case "PUT":
						body := read()
						id := keyString(body["id"])
						for name, value := range body {
							keyRecords[id][name] = value
						}
						send(keyRecords[id])
					}
				case path == "/api/token/91":
					http.Error(w, "detail unavailable", http.StatusForbidden)
				case restrictKeyReveal && path == "/api/token/17/key":
					revealCalls++
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"success":false,"message":"系统访问令牌不能读取密钥，请在网页登录后查看"}`))
				case strings.HasPrefix(path, "/api/v1/keys/") || strings.HasPrefix(path, "/api/token/"):
					id := strings.Split(strings.TrimPrefix(strings.TrimPrefix(path, "/api/v1/keys/"), "/api/token/"), "/")[0]
					record := keyRecords[id]
					if r.Method == "PUT" {
						for k, v := range read() {
							record[k] = v
						}
					}
					send(record)
				case path == "/api/v1/admin/accounts/data":
					id := r.URL.Query().Get("ids")
					send(map[string]any{"accounts": []any{accounts[id]}})
				case path == "/api/v1/admin/accounts":
					if r.Method == "GET" {
						list(accounts)
						return
					}
					body := read()
					id := 2 + accountCreates
					body["id"] = id
					body["schedulable"] = true
					accounts[strconv.Itoa(id)] = body
					accountCreates++
					send(body)
				case strings.HasPrefix(path, "/api/v1/admin/accounts/"):
					fields := strings.Split(strings.TrimPrefix(path, "/api/v1/admin/accounts/"), "/")
					id := fields[0]
					record := accounts[id]
					if r.Method == "GET" {
						send(record)
						return
					}
					body := read()
					if id == "5" {
						reuseWrites++
						if len(body) != 1 || body["group_ids"] == nil {
							t.Error("reuse changed fields other than group_ids")
						}
					}
					if id == "1" && body["group_ids"] != nil && failSwitch {
						failSwitch = false
						http.Error(w, "temporary failure", 503)
						return
					}
					for name, value := range body {
						record[name] = value
					}
					send(record)
				default:
					t.Errorf("unexpected route %s %s", r.Method, path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			siteSession := upstream.Session{Platform: platform, BaseURL: server.URL, AccessToken: "upstream-fixture"}
			rate := 0.15
			site := &upstream.Site{ID: "site", BaseURL: "https://api.foxrouter.com", UserID: "user", AdminAccountID: "workspace", Platform: platform, Session: &siteSession, Metrics: upstream.Metrics{Groups: []upstream.GroupInfo{{ID: "3", Multiplier: &rate}}}}
			site.Settings.GroupAPIURLs = map[string]string{"3": apiServer.URL + "/gateway/v1/"}
			svc := NewService(repo, upstream.NewPlatformService(upstream.NewHTTPClient(server.Client())), realConnectLookup{site: site})
			if err := svc.EnsureSchema(ctx); err != nil {
				t.Fatal(err)
			}
			runner := jobs.New(db)
			if err := runner.EnsureSchema(ctx); err != nil {
				t.Fatal(err)
			}
			manager, err := NewKeyManagement(ctx, db, svc, runner)
			if err != nil {
				t.Fatal(err)
			}
			conn := RealConnection{ID: "connection", UserID: "user", WorkspaceAdminAccountID: "workspace", UpstreamSiteID: "site", UpstreamGroupID: "3", UpstreamKeyID: "7", UpstreamKey: oldCredential, AdminAccountID: "1", AdminAccountName: "source-account-name", OwnGroupIDs: []string{"8", "9"}, GroupType: "openai", CreatedAt: time.Now().Format(time.RFC3339Nano)}
			if err = repo.SaveRealConnection(ctx, conn); err != nil {
				t.Fatal(err)
			}
			_, err = manager.reserveBindingNames(ctx, "user", "workspace", []bindingNameRow{{ConnectionID: conn.ID, GroupID: "8", Slug: "foxrouter"}, {ConnectionID: conn.ID, GroupID: "9", Slug: "foxrouter"}})
			if err != nil {
				t.Fatal(err)
			}
			task := managedBindingJob{Plan: bindingPlan{ID: conn.ID, Targets: []bindingTarget{
				{GroupID: "8", Name: "foxrouter-pro-0.15x-001", Number: 1},
				{GroupID: "9", Name: "foxrouter-ultra-0.15x-002", Number: 2},
			}}, Selection: bindingSelection{Retain: "8"}, KeyID: "7", AccountID: "1"}
			admin := upstream.Session{Platform: upstream.PlatformSub2API, BaseURL: server.URL, AccessToken: "admin-fixture"}
			if _, err = manager.executeBinding(ctx, conn, site, admin, task); err == nil {
				t.Fatal("fixture did not interrupt split")
			}
			if len(accounts["1"]["group_ids"].([]any)) != 2 {
				t.Fatal("original path was removed before successful cutover")
			}
			if _, err = manager.executeBinding(ctx, conn, site, admin, task); err != nil {
				t.Fatal(err)
			}
			if accountCreates != 1 || keyCreates != 1 {
				t.Fatalf("retry duplicated resources: keys=%d accounts=%d", keyCreates, accountCreates)
			}
			all, err := repo.ListRealConnections(ctx, "user", "workspace")
			if err != nil || len(all) != 2 {
				t.Fatalf("expected two bindings, count=%d err=%v", len(all), err)
			}
			for _, entry := range all {
				if len(entry.OwnGroupIDs) != 1 || entry.AdminAccountName != keyRecords[entry.UpstreamKeyID]["name"] {
					t.Fatalf("wrong groups or mismatched remote names for %s", entry.ID)
				}
			}
			if !slices.Equal(accounts["1"]["group_ids"].([]any), []any{float64(8)}) {
				t.Fatal("retained account has wrong groups")
			}
			state := State{UserID: "user", AdminAccountID: "workspace", Session: admin}
			if err = repo.Save(ctx, state); err != nil {
				t.Fatal(err)
			}
			// Existing split bindings and new groups share an upstream group.
			req := RealConnectRequest{UpstreamGroupID: "3", OwnGroupIDs: []string{"8", "10", "11"}}
			created, err := manager.connectManaged(ctx, "user", &state, site, req, "openai", "Upstream Pro")
			if err != nil {
				t.Fatal(err)
			}
			if len(created.Connections) != 3 || created.Connections[0].ID != conn.ID || keyCreates != 3 || accountCreates != 3 {
				t.Fatalf("existing binding was not reused or new groups shared a resource: bindings=%d keys=%d accounts=%d", len(created.Connections), keyCreates, accountCreates)
			}
			for i, binding := range created.Connections[1:] {
				groupID := req.OwnGroupIDs[i+1]
				accountGroups := accounts[binding.AdminAccountID]["group_ids"].([]any)
				if !slices.Equal(binding.OwnGroupIDs, []string{groupID}) || len(accountGroups) != 1 || keyString(accountGroups[0]) != groupID || binding.AdminAccountName != keyRecords[binding.UpstreamKeyID]["name"] {
					t.Fatalf("new binding did not get its own named key and forwarding group: %s", binding.ID)
				}
			}
			otherModel := "do-not-overwrite-existing"
			req.TestModelID = &otherModel
			retry, err := manager.connectManaged(ctx, "user", &state, site, req, "openai", "Upstream Pro")
			if err != nil || len(retry.Connections) != 3 || retry.Connections[1].ID != created.Connections[1].ID || keyCreates != 3 || accountCreates != 3 {
				t.Fatalf("repeat request did not reuse existing bindings: %v", err)
			}
			svc.SetAdminAccountResolver(realConnectAccounts{id: "workspace"})
			manual := map[string]any{"id": 89, "name": "my-personal-name", "key": "manual-fixture-value-1234", "group_id": 3, "status": "active", "quota": 10}
			if platform == upstream.PlatformNewAPI {
				manual["group"] = "3"
				manual["status"] = 1
			}
			keyRecords["89"] = manual
			options, err := svc.ListUpstreamKeys(ctx, "user", site.ID)
			raw, _ := json.Marshal(options)
			if err != nil || strings.Contains(string(raw), "manual-fixture-value") || !strings.Contains(string(raw), "my-personal-name") {
				t.Fatalf("invalid Key picker: %v", err)
			}
			bind := RealBindRequest{UpstreamSiteID: site.ID, UpstreamKeyID: "89", UpstreamGroupID: "3", OwnGroupIDs: []string{"13"}, GroupType: "openai"}
			original, _ := json.Marshal(manual)
			bind.PendingKey = &PendingKeyInput{TokenID: "89", OwnGroupID: "13", Key: "wrong-fixture-value"}
			if _, err = svc.RealBind(ctx, "user", bind); err == nil || accountCreates != 3 {
				t.Fatal("supplied Key mismatch was ignored")
			}
			bind.PendingKey = nil
			linked, err := svc.RealBind(ctx, "user", bind)
			if err != nil {
				t.Fatal(err)
			}
			repeated, err := svc.RealBind(ctx, "user", bind)
			after, _ := json.Marshal(manual)
			if err != nil || linked.Connection.ID != repeated.Connection.ID || linked.Connection.AdminAccountID == "" || linked.Connection.UpstreamKeyID != "89" || linked.Connection.UpstreamKey != manual["key"] || accountCreates != 4 || keyCreates != 3 || string(original) != string(after) {
				t.Fatalf("existing Key provisioning failed: %v", err)
			}
			// The remote operator has added group 15 and paused the account.
			account := accounts[linked.Connection.AdminAccountID]
			account["group_ids"] = []any{float64(13), float64(15)}
			account["schedulable"] = false
			settings := UpdateRealConnectionGroupsRequest{ConnectionID: linked.Connection.ID, OwnGroupIDs: []string{"13"}}
			if _, err := svc.UpdateRealConnectionGroups(ctx, "user", settings); err != nil || reuseWrites != 0 {
				t.Fatalf("settings save replaced remote membership: %v", err)
			}
			reuse := UpdateRealConnectionGroupsRequest{ReuseAccount: true, ConnectionID: linked.Connection.ID}
			for _, group := range []string{"8", "17", "18", "999"} {
				reuse.OwnGroupIDs = []string{group}
				if _, err := svc.UpdateRealConnectionGroups(ctx, "user", reuse); err == nil || reuseWrites != 0 {
					t.Fatalf("accepted conflicting or unavailable group %s", group)
				}
			}
			operation := managedConnectionID("user", "workspace", site.ID, "3", "16")
			if _, _, _, err = manager.progress(ctx, "user", "workspace", operation, site.ID, "16"); err != nil {
				t.Fatal(err)
			}
			if err = manager.saveProgress(ctx, "user", "workspace", operation, "16", "99", "", "selected"); err != nil {
				t.Fatal(err)
			}
			reuse.OwnGroupIDs = []string{"16", "19", "16"}
			if _, err := svc.UpdateRealConnectionGroups(ctx, "user", reuse); err == nil || reuseWrites != 0 {
				t.Fatal("overwrote a pending account creation")
			}
			if err = manager.saveProgress(ctx, "user", "workspace", operation, "16", "99", "", "creating"); err != nil {
				t.Fatal(err)
			}
			for attempt := 0; attempt < 2; attempt++ {
				result, err := svc.UpdateRealConnectionGroups(ctx, "user", reuse)
				if err != nil || result.AdminAccountID != linked.Connection.AdminAccountID || !slices.Equal(result.OwnGroupIDs, []string{"13", "15", "16", "19"}) {
					t.Fatalf("failed to merge memberships: groups=%v err=%v", result.OwnGroupIDs, err)
				}
			}
			var reserved bool
			if err = db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM managed_binding_progress WHERE operation_id IN ($1,$2))", operation, linked.Connection.ID).Scan(&reserved); err != nil || reserved {
				t.Fatalf("stale creation or reservation left after reuse: %v", err)
			}
			if reuseWrites != 1 || account["schedulable"] != false || accountCreates != 4 || keyCreates != 3 ||
				!slices.Equal(account["group_ids"].([]any), []any{float64(13), float64(15), float64(16), float64(19)}) {
				t.Fatal("reuse changed account settings, dropped groups or duplicated resources")
			}
			bind.OwnGroupIDs = []string{"14"}
			if _, err = svc.RealBind(ctx, "user", bind); err == nil {
				t.Fatal("duplicate Key binding")
			}
			keyRecords["90"] = map[string]any{"id": 90, "group": "4", "group_id": 4, "key": "different-fixture-value"}
			bind.UpstreamKeyID = "90"
			if _, err = svc.RealBind(ctx, "user", bind); err == nil {
				t.Fatal("wrong group accepted")
			}
			if platform == upstream.PlatformSub2API {
				keyRecords["90"] = map[string]any{"id": 90, "name": "only-a-mask", "key_masked": "manual****1234", "group_id": 3}
				var pending *pendingKeyError
				if _, err = svc.RealBind(ctx, "user", bind); !errors.As(err, &pending) || pending.TokenID != "90" || pending.OwnGroupID != "14" {
					t.Fatalf("expected masked Key prompt, got %v", err)
				}
				bind.PendingKey = &PendingKeyInput{TokenID: "90", OwnGroupID: "14", Key: "unmatched-fixture-1234"}
				if _, err = svc.RealBind(ctx, "user", bind); !errors.As(err, &pending) || keyChecks != 0 {
					t.Fatal("mismatched mask accepted")
				}
				bind.PendingKey.Key = "manual-fixture-value-1234"
				if _, err = svc.RealBind(ctx, "user", bind); err != nil || keyChecks != 1 || accountCreates != 5 || keyCreates != 3 {
					t.Fatalf("masked Key verification failed: %v", err)
				}
				return
			}
			restrictKeyReveal = true
			req.OwnGroupIDs = []string{"12"}
			req.TestModelID = nil
			_, err = manager.connectManaged(ctx, "user", &state, site, req, "openai", "Upstream Pro")
			var pending *pendingKeyError
			if !errors.As(err, &pending) || pending.TokenID != "17" || pending.OwnGroupID != "12" ||
				pending.Message != upstream.ErrorTokenWebLoginRequired || keyCreates != 4 || accountCreates != 4 {
				t.Fatalf("expected a pending Key before provisioning: pending=%+v keys=%d accounts=%d err=%v", pending, keyCreates, accountCreates, err)
			}
			req.PendingKey = &PendingKeyInput{OwnGroupID: "12", TokenID: "17", Key: "abcd987654321098wxyz"}
			_, err = manager.connectManaged(ctx, "user", &state, site, req, "openai", "Upstream Pro")
			if !errors.As(err, &pending) || pending.Message != ErrorPastedKeyUnverified || pending.HTTPStatus != 401 ||
				pending.APIURL != site.Settings.GroupAPIURLs["3"] || keyCreates != 4 || accountCreates != 4 || keyChecks != 1 {
				t.Fatalf("wrong key should fail upstream verification: keys=%d accounts=%d key checks=%d err=%v", keyCreates, accountCreates, keyChecks, err)
			}
			req.PendingKey.Key = "sk-" + restrictedKey
			resumed, err := manager.connectManaged(ctx, "user", &state, site, req, "openai", "Upstream Pro")
			if revealCalls != 1 || err != nil || resumed.Connection.UpstreamKeyID != "17" || resumed.Connection.UpstreamKey != req.PendingKey.Key || keyCreates != 4 || accountCreates != 5 {
				t.Fatalf("resume should provision only the missing account: keys=%d accounts=%d err=%v", keyCreates, accountCreates, err)
			}
			keyRecords["91"] = map[string]any{"id": 91, "group": "3", "key": "abcd********wxyz", "status": 1, "name": "only-in-list"}
			bind.UpstreamKeyID = "91"
			bind.PendingKey = &PendingKeyInput{OwnGroupID: "14", TokenID: "91", Key: "sk-" + restrictedKey}
			if _, err = svc.RealBind(ctx, "user", bind); err != nil || accountCreates != 6 || keyCreates != 4 || revealCalls != 1 || keyChecks != 3 {
				t.Fatalf("direct paste with list-only metadata failed: %v", err)
			}
		})
	}
}

func TestManagedUsageAggregatesRemainCompleteWithPaginatedLogs(t *testing.T) {
	ctx := context.Background()
	db := securityTestDatabase(t)
	repo := NewRepository(db)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key_id") != "7" {
			t.Error("usage request missing key ID")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/usage/dashboard/snapshot-v2" {
			_, _ = w.Write([]byte(`{"data":{"granularity":"day","start_date":"2026-11-22","end_date":"2026-11-22","trend":[{"date":"2026-11-22","requests":9999,"actual_cost":6.25}],"models":[{"model":"gpt","requests":9999,"actual_cost":6.25}]}}`))
			return
		}
		if r.URL.Path == "/api/v1/usage" && r.URL.Query().Get("page") == "1" {
			_, _ = w.Write([]byte(`{"data":{"items":[{"id":2,"api_key_id":7,"created_at":"2026-11-22T08:00:00+08:00","actual_cost":0.01,"model":"gpt","ip_address":"192.0.2.1"}],"total":9999}}`))
			return
		}
		t.Errorf("unexpected native usage request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	session := upstream.Session{Platform: upstream.PlatformSub2API, BaseURL: server.URL, AccessToken: "fixture-auth"}
	site := &upstream.Site{ID: "site", UserID: "user", AdminAccountID: "workspace", Platform: session.Platform, Session: &session}
	client := upstream.NewPlatformService(upstream.NewHTTPClient(server.Client()))
	manager, err := NewKeyManagement(ctx, db, NewService(repo, client, nil), jobs.New(db))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 22, 0, 0, 0, 0, usageZone)
	report, err := manager.readKeyUsage(ctx, "user", "workspace", site, "7", "day", start, start.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if report.State != "complete" || report.Total.Requests != 9999 || report.Total.Amount == nil || *report.Total.Amount != 6.25 || len(report.Logs) != 1 || report.Logs[0].IP != "192.0.2.1" {
		t.Fatalf("unexpected aggregate or recent logs: %+v", report)
	}
}
