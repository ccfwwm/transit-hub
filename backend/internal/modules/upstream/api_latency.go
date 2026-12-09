package upstream

import (
	"context"
	"errors"
	"net/http"
	"time"

	"transithub/backend/internal/shared/authctx"
	"transithub/backend/internal/shared/httpjson"
)

const apiLatencyTimeout = 8 * time.Second

type apiLatencyResult struct {
	LatencyMS  int64     `json:"latencyMs"`
	StatusCode int       `json:"statusCode"`
	CheckedAt  time.Time `json:"checkedAt"`
}

func (h *Handler) apiLatency(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid, ok := authctx.UserID(ctx)
	if !ok {
		httpjson.WriteError(w, http.StatusUnauthorized, "auth.errors.unauthorized")
		return
	}
	aid, err := h.requireWorkspace(ctx, uid)
	if err != nil {
		writeWorkspaceError(w, err)
		return
	}
	site, err := h.service.GetSite(ctx, r.PathValue("id"))
	if err != nil || site == nil || site.UserID != uid || site.AdminAccountID != aid {
		httpjson.WriteError(w, http.StatusNotFound, "上游不存在")
		return
	}
	if site.IsDisabled() {
		writeUpstreamError(w, ErrSiteDisabled)
		return
	}
	base, err := NormalizeRoutingURL(EffectiveAPIURL(*site, "", ""))
	if err != nil || base == "" {
		httpjson.WriteError(w, http.StatusBadRequest, "上游 API 地址无效")
		return
	}

	ctx, cancel := context.WithTimeout(ctx, apiLatencyTimeout)
	defer cancel()
	ctx, release, err := site.availability.requestContext(ctx)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	defer release()
	result, err := h.service.platformService.httpClient.measureAPILatency(ctx, base, site.SkipTLSVerify)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			httpjson.WriteError(w, http.StatusGatewayTimeout, "上游 API 响应超时")
		} else {
			httpjson.WriteError(w, http.StatusBadGateway, "无法连接上游 API")
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, http.StatusOK, result)
}

// Measure the HTTP round trip to the configured API endpoint up to the
// response headers. The models endpoint can answer with 401 without a Key.
func (c *HTTPClient) measureAPILatency(ctx context.Context, base string, skipTLS bool) (apiLatencyResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiProbeURL(base, "/v1/models"), nil)
	if err != nil {
		return apiLatencyResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", BrowserUserAgent)
	client := &http.Client{
		Transport: c.requestClient(skipTLS).Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	started := time.Now()
	res, err := client.Do(req)
	if err != nil {
		return apiLatencyResult{}, err
	}
	finished := time.Now()
	res.Body.Close()
	return apiLatencyResult{LatencyMS: finished.Sub(started).Milliseconds(), StatusCode: res.StatusCode, CheckedAt: finished.UTC()}, nil
}
