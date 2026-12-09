package my_sites

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"transithub/backend/internal/modules/jobs"
	"transithub/backend/internal/modules/upstream"
	"transithub/backend/internal/shared/authctx"
)

func TestBoundKeyCleanupIsScopedAndResumesAfterPartialFailure(t *testing.T) {
	db := securityTestDatabase(t)
	ctx := t.Context()
	const key = "fixture-bound-key-0123456789"
	keys := map[string]string{"7": key, "8": "independent-key", "9": "another-site-key"}
	targets := map[string]string{"41": key, "42": key, "43": "another-site-key"}
	var mu sync.Mutex
	var failing atomic.Bool
	failing.Store(true)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		write := func(data any) { json.NewEncoder(w).Encode(map[string]any{"data": data}) }
		switch r.URL.Path {
		case "/api/v1/auth/me":
			write(map[string]any{"role": "admin"})
		case "/api/v1/keys":
			var records []any
			for id, secret := range keys {
				records = append(records, map[string]any{"id": id, "key": secret})
			}
			write(records)
		default:
			if id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/admin/accounts/"); ok && targets[id] != "" {
				if r.Method == http.MethodDelete {
					if id == "42" && failing.Load() {
						http.Error(w, "temporary error", http.StatusServiceUnavailable)
						return
					}
					delete(targets, id)
					write(nil)
				} else {
					write(map[string]any{"id": id, "type": "apikey", "platform": "openai", "credentials": map[string]any{"api_key": targets[id]}})
				}
				return
			}
			if id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/keys/"); ok && keys[id] != "" {
				if r.Method == http.MethodDelete {
					delete(keys, id)
					write(nil)
				} else {
					write(map[string]any{"id": id, "key": keys[id]})
				}
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	repo := NewRepository(db)
	site := &upstream.Site{ID: "s", UserID: "u", AdminAccountID: "w", Platform: upstream.PlatformSub2API,
		Session: &upstream.Session{Platform: upstream.PlatformSub2API, BaseURL: api.URL, AccessToken: "upstream"}}
	svc := NewService(repo, upstream.NewPlatformService(upstream.NewHTTPClient(api.Client())), realConnectLookup{site})
	svc.accounts = realConnectAccounts{"w"}
	if err := svc.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, State{UserID: "u", AdminAccountID: "w", Session: upstream.Session{
		Platform: upstream.PlatformSub2API, BaseURL: api.URL, AccessToken: "admin",
	}}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, site, keyID, key, target string }{
		{"c1", "s", "7", key, "41"},
		{"c2", "s", "7", key, "42"},
		{"c3", "other", "9", "another-site-key", "43"},
	} {
		err := repo.SaveRealConnection(ctx, RealConnection{ID: row.id, UserID: "u", WorkspaceAdminAccountID: "w",
			UpstreamSiteID: row.site, UpstreamKeyID: row.keyID, UpstreamKey: row.key, AdminAccountID: row.target, CreatedAt: time.Now().Format(time.RFC3339)})
		if err != nil {
			t.Fatal(err)
		}
	}
	j := jobs.New(db)
	if err := j.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	k, err := NewKeySecurity(db, svc, nil, j, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewKeyManagement(ctx, db, svc, j); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	k.Register(mux)
	request := func(method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/upstream-sites/s/bound-key-cleanup", strings.NewReader(body))
		r = r.WithContext(authctx.WithUserID(r.Context(), "u"))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	var preview struct {
		Keys, Bindings int
		Version        string
	}
	w := request(http.MethodGet, "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.Keys != 1 || preview.Bindings != 2 {
		t.Fatalf("preview should contain one shared key and two bindings: %d %s", w.Code, w.Body)
	}
	if w := request(http.MethodPost, `{"version":"stale"}`); w.Code != http.StatusConflict {
		t.Fatalf("stale confirmation was accepted: %d", w.Code)
	}
	w = request(http.MethodPost, string(encodeBindingPayload(map[string]string{"version": preview.Version})))
	if w.Code != http.StatusAccepted {
		t.Fatalf("job was not accepted: %d %s", w.Code, w.Body)
	}
	var payload []byte
	if err := db.QueryRow(ctx, `SELECT payload FROM operation_items WHERE id='s/7'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), key) {
		t.Fatal("job contains a plaintext key")
	}
	if _, err := k.runBoundKeyCleanup(ctx, "u", "w", "s/7", payload); err == nil {
		t.Fatal("partial remote failure should be reported")
	}
	mu.Lock()
	firstTargetDeleted, upstreamRetained := targets["41"] == "", keys["7"] != ""
	mu.Unlock()
	if !firstTargetDeleted || !upstreamRetained {
		t.Fatal("upstream key was not preserved for the remaining target")
	}
	if removed, err := k.pruneDeletedBindings(ctx, "u", "w", "s"); err != nil || removed != 0 {
		t.Fatalf("audit must leave partial cleanup bindings available for retry: %d %v", removed, err)
	}
	failing.Store(false)
	if _, err := k.runBoundKeyCleanup(ctx, "u", "w", "s/7", payload); err != nil {
		t.Fatal(err)
	}
	if _, err := k.runBoundKeyCleanup(ctx, "u", "w", "s/7", payload); err != nil {
		t.Fatal("already-completed cleanup should be idempotent:", err)
	}
	mu.Lock()
	inScopeDeleted := keys["7"] == "" && targets["41"] == "" && targets["42"] == ""
	outOfScopeRetained := keys["8"] != "" && keys["9"] != "" && targets["43"] != ""
	mu.Unlock()
	connections, err := repo.ListRealConnections(ctx, "u", "w")
	if err != nil || len(connections) != 1 || connections[0].ID != "c3" || !inScopeDeleted || !outOfScopeRetained {
		t.Fatal("cleanup scope was not preserved", err)
	}
}
