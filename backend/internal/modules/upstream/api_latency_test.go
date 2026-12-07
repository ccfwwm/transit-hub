package upstream

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"transithub/backend/internal/shared/authctx"
)

func TestAPILatencyUsesConfiguredAPIAndEnforcesWorkspace(t *testing.T) {
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/provider/v1/models" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected probe request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer api.Close()

	cache := newFakeSiteCache()
	cache.add(&Site{ID: "site", UserID: "user", AdminAccountID: "workspace", BaseURL: "https://management.example",
		Settings: SiteSettings{DefaultAPIURL: api.URL + "/provider/v1"}, Session: &Session{AccessToken: "private"}})
	service := NewService(NewPlatformService(NewHTTPClient(api.Client())), nil, nil, cache)
	resolver := &fakeAccountResolver{current: map[string]string{"user": "other-workspace", "other-user": "workspace"}}
	mux := http.NewServeMux()
	RegisterRoutes(mux, service, resolver)
	request := func(user string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/upstream-sites/site/api-latency", nil)
		if user != "" {
			req = req.WithContext(authctx.WithUserID(req.Context(), user))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	if got := request("").Code; got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", got)
	}
	for _, user := range []string{"user", "other-user"} {
		if got := request(user).Code; got != http.StatusNotFound {
			t.Fatalf("out-of-scope status for %s = %d", user, got)
		}
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("out-of-scope probes = %d", got)
	}
	resolver.current["user"] = "workspace"
	response := request("user")
	if response.Code != http.StatusOK {
		t.Fatalf("response = %d %s", response.Code, response.Body)
	}
	var result apiLatencyResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.StatusCode != http.StatusUnauthorized || result.LatencyMS < 0 || result.CheckedAt.IsZero() || calls.Load() != 1 {
		t.Fatalf("unexpected measurement: %+v, probes = %d", result, calls.Load())
	}
}

func TestAPILatencyReportsRedirectWithoutFollowing(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected redirect followed: %s", r.URL.Path)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	}))
	defer api.Close()
	result, err := NewHTTPClient(api.Client()).measureAPILatency(t.Context(), api.URL, false)
	if err != nil || result.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect status, got %+v, %v", result, err)
	}
}
