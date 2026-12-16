package upstream

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVerifyPastedKeyThroughAPI(t *testing.T) {
	for _, platform := range []Platform{PlatformSub2API, PlatformNewAPI} {
		t.Run(string(platform), func(t *testing.T) {
			for _, test := range []struct {
				name        string
				masked      string
				models      string
				modelStatus int
				usage       string
				usageStatus int
				wantError   string
				wantCalls   int
			}{
				{name: "models without usage support", masked: "abcd****wxyz", models: `{"data":[{"id":"gpt"}]}`, wantCalls: 1},
				{name: "empty model directory", models: `{"data":[]}`, wantCalls: 1},
				{name: "short visible prefix", masked: "ab****", models: `[]`, wantCalls: 1},
				{name: "different Key", masked: "other****wxyz", wantError: ErrorAuth},
				{name: "unauthorized", models: `{"error":{}}`, modelStatus: 401, wantError: ErrorAuth, wantCalls: 1},
				{name: "forbidden", modelStatus: 403, usageStatus: 403, wantError: ErrorForbidden, wantCalls: 2},
				{name: "rate limited", modelStatus: 429, wantError: ErrorRateLimited, wantCalls: 2},
				{name: "server unavailable", modelStatus: 503, wantError: ErrorUnavailable, wantCalls: 2},
				{name: "usage fallback", modelStatus: 404, wantCalls: 2},
				{name: "HTML fallback", models: `<html>console</html>`, wantCalls: 3},
				{name: "error payload", models: `{"success":false,"data":[]}`, usage: `{}`, wantError: ErrorInvalidResponse, wantCalls: 2},
				{name: "invalid usage", modelStatus: 404, usage: `{"isValid":false}`, wantError: ErrorInvalidResponse, wantCalls: 2},
			} {
				t.Run(test.name, func(t *testing.T) {
					calls := 0
					key := "abcd123456789012wxyz"
					if platform == PlatformNewAPI {
						key = "sk-" + key
					}
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls++
						if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+key ||
							r.Header.Get("Cookie") != "" || r.Header.Get("New-Api-User") != "" {
							t.Error("verification must authenticate using the Key alone")
						}
						w.Header().Set("Content-Type", "application/json")
						if r.URL.Path == "/gateway/v1/models" {
							if test.modelStatus != 0 {
								w.WriteHeader(test.modelStatus)
							}
							_, _ = w.Write([]byte(test.models))
							return
						}
						expectedPath := "/gateway/v1/usage"
						usage := `{"isValid":true,"balance":124.99,"planName":"API"}`
						if platform == PlatformNewAPI {
							expectedPath = "/gateway/api/usage/token/"
							usage = `{"data":{"object":"token_usage"}}`
						}
						if r.URL.Path != expectedPath {
							t.Errorf("unexpected path %s", r.URL.Path)
						}
						if test.usageStatus != 0 {
							w.WriteHeader(test.usageStatus)
						}
						if test.usage != "" {
							usage = test.usage
						}
						_, _ = w.Write([]byte(usage))
					}))
					defer server.Close()
					service := NewPlatformService(NewHTTPClient(server.Client()))
					record := map[string]any{"id": 7, "name": "selected", "key_masked": test.masked}
					got, err := service.VerifyPastedKey(context.Background(), platform, record, APIKeyProbeOptions{
						BaseURL: server.URL + "/gateway/v1/", APIKey: "  " + key + "  ",
					})
					if test.wantError == "" {
						if err != nil || got != key {
							t.Fatalf("expected valid API Key, err=%v", err)
						}
					} else {
						var requestErr *RequestError
						if !errors.As(err, &requestErr) || requestErr.MessageKey != test.wantError || got != "" {
							t.Fatalf("expected %s, got %v", test.wantError, err)
						}
					}
					if calls != test.wantCalls {
						t.Errorf("requests=%d, want %d", calls, test.wantCalls)
					}
				})
			}
		})
	}
}

func TestVerifyPastedKeyDisabledAndNetworkFailure(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		site := Site{Settings: SiteSettings{Disabled: true}}
		if tracked {
			site.availability = newSiteAvailability(true)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("disabled site received a request")
		}))
		service := NewPlatformService(NewHTTPClient(server.Client()))
		_, err := service.VerifyPastedKey(context.Background(), PlatformSub2API, nil, site.GuardProbe(APIKeyProbeOptions{BaseURL: server.URL, APIKey: "fixture-key"}))
		server.Close()
		if !errors.Is(err, ErrSiteDisabled) {
			t.Fatalf("expected disabled error, got %v", err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	service := NewPlatformService(NewHTTPClient(&http.Client{Timeout: time.Second}))
	server.Close()
	_, err := service.VerifyPastedKey(context.Background(), PlatformSub2API, nil, APIKeyProbeOptions{BaseURL: server.URL, APIKey: "fixture-key"})
	var requestErr *RequestError
	if !errors.As(err, &requestErr) || requestErr.MessageKey != ErrorNetwork {
		t.Fatalf("expected network error, got %v", err)
	}
}
