package upstream

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"transithub/backend/internal/shared/authctx"
)

func TestSiteAvailabilityStopsRequestsFromExistingSnapshots(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
				t.Error("request was not cancelled after disabling the site")
			}
		}
		w.Write([]byte(`{"data":[]}`))
	}))
	defer remote.Close()

	cache := newFakeSiteCache()
	cache.add(&Site{
		ID: "site", UserID: "user", AdminAccountID: "workspace", BaseURL: remote.URL, Platform: PlatformSub2API,
		Session: &Session{Platform: PlatformSub2API, BaseURL: remote.URL, AccessToken: "upstream-token"},
	})
	service := NewService(NewPlatformService(NewHTTPClient(remote.Client())), nil, nil, cache)
	resolver := &fakeAccountResolver{current: map[string]string{"user": "workspace", "other": "workspace"}}
	mux := http.NewServeMux()
	RegisterRoutes(mux, service, resolver)
	call := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/upstream-sites/site/"+path, strings.NewReader(body))
		req = req.WithContext(authctx.WithUserID(req.Context(), user))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	site, err := service.GetSite(t.Context(), "site")
	if err != nil || site == nil {
		t.Fatalf("site unavailable: %v", err)
	}
	session := *site.Session
	result := make(chan error, 1)
	go func() {
		_, err := service.platformService.ListSub2APIKeys(session)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request never started")
	}
	if w := call("other", http.MethodPatch, "availability", `{"disabled":true}`); w.Code != http.StatusNotFound {
		t.Fatalf("other user can change availability: %d", w.Code)
	}
	if w := call("user", http.MethodPatch, "availability", `{"disabled":true}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"disabled":true`) {
		t.Fatalf("disable returned %d %s", w.Code, w.Body)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("in-flight request completed successfully after being disabled")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight request was not cancelled")
	}
	if _, err := service.platformService.ListSub2APIKeys(session); !errors.Is(err, ErrSiteDisabled) {
		t.Fatalf("queued request returned %v", err)
	}
	if w := call("user", http.MethodPost, "api-latency", ""); w.Code != http.StatusConflict || calls.Load() != 1 {
		t.Fatalf("disabled latency probe returned %d, total requests %d", w.Code, calls.Load())
	}
	if w := call("user", http.MethodPatch, "availability", `{"disabled":false}`); w.Code != http.StatusOK {
		t.Fatalf("enable returned %d %s", w.Code, w.Body)
	}
	if _, err := service.platformService.ListSub2APIKeys(session); err != nil || calls.Load() != 2 {
		t.Fatalf("re-enabled request failed: %v, total requests %d", err, calls.Load())
	}
}
