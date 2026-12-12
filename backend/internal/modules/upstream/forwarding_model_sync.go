package upstream

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
)

type ForwardingModelSync struct {
	ForwardingModelSettings
	Added              int `json:"added"`
	UpstreamCount      int `json:"upstreamCount"`
	MediaNeedsProtocol int `json:"mediaNeedsProtocol"`
}

func (s *PlatformService) SyncForwardingModels(ctx context.Context, session Session, id string, site Site, groupID, route, key string) (ForwardingModelSync, error) {
	var result ForwardingModelSync
	if site.IsDisabled() {
		return result, ErrSiteDisabled
	}
	key = strings.TrimSpace(key)
	if key == "" || strings.Contains(key, "*") {
		return result, ModelSettingsError("对接缺少完整的上游 Key")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	record, err := s.forwardingAccountRecord(ctx, session, id)
	if err != nil {
		return result, ModelSettingsError(securityRequestError("读取 Sub2API 转发账号失败", err).Error())
	}
	result.ForwardingModelSettings, err = forwardingModelSettings(record)
	if err != nil {
		return result, err
	}
	credentials := record["credentials"].(map[string]any)
	baseURL := EffectiveAPIURL(site, groupID, route)
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		MonitorAPIBase(baseURL) == "" || MonitorAPIBase(baseURL) != MonitorAPIBase(safeString(credentials, "base_url")) {
		return result, ModelSettingsError("对接 API 地址与 Sub2API 转发账号地址不一致")
	}
	platform := safeString(record, "platform")
	models, err := s.fetchForwardingCatalog(ctx, site, baseURL, key, platform)
	if err != nil {
		return result, err
	}
	result.UpstreamCount = len(models)
	if result.MediaModels != nil {
		return syncConfiguredMediaModels(result, record, models), nil
	}
	// Re-read after discovery so account edits made during the upstream request are preserved.
	current, err := s.forwardingAccountRecord(ctx, session, id)
	if err != nil {
		return result, ModelSettingsError(securityRequestError("重新读取 Sub2API 转发账号失败", err).Error())
	}
	result.ForwardingModelSettings, err = forwardingModelSettings(current)
	if err != nil {
		return result, err
	}
	credentials = current["credentials"].(map[string]any)
	if safeString(current, "platform") != platform || MonitorAPIBase(baseURL) != MonitorAPIBase(safeString(credentials, "base_url")) {
		return result, ModelSettingsError("转发账号配置已改变，请重试")
	}
	existing, ok := credentials["model_mapping"].(map[string]any)
	if !ok && credentials["model_mapping"] != nil && credentials["model_mapping"] != "" {
		return result, ModelSettingsError("Sub2API 模型映射格式无效")
	}
	mapping := make(map[string]any, len(existing)+len(models))
	maps.Copy(mapping, existing)
	for _, model := range models {
		if forwardingModelCovered(existing, platform, model) {
			continue
		}
		mapping[model] = model
		result.Added++
	}
	if result.Added == 0 {
		return result, nil
	}
	if site.IsDisabled() {
		return result, ErrSiteDisabled
	}
	update := maps.Clone(credentials)
	update["model_mapping"] = mapping
	if err := s.putForwardingModelSettings(ctx, session, id, map[string]any{"credentials": update}); err != nil {
		return result, err
	}
	saved, err := s.forwardingAccountRecord(ctx, session, id)
	if err != nil {
		return result, ModelSettingsError(securityRequestError("回读 Sub2API 转发账号失败，请重试核对", err).Error())
	}
	savedCredentials, _ := saved["credentials"].(map[string]any)
	if !reflect.DeepEqual(savedCredentials["model_mapping"], mapping) {
		return result, ModelSettingsError("Sub2API 模型映射回读不一致")
	}
	result.ForwardingModelSettings, err = forwardingModelSettings(saved)
	return result, err
}

func forwardingModelCovered(existing map[string]any, platform, model string) bool {
	if _, ok := existing[model]; ok {
		return true
	}
	for pattern := range existing {
		if prefix, wildcard := strings.CutSuffix(pattern, "*"); wildcard && strings.HasPrefix(model, prefix) {
			return true
		}
	}
	// Sub2API normalizes this Gemini alias when it has no exact mapping.
	if (platform == "gemini" || platform == "antigravity") && model == "gemini-3.1-pro-preview-customtools" {
		return forwardingModelCovered(existing, platform, "gemini-3.1-pro-preview")
	}
	return false
}

func syncConfiguredMediaModels(result ForwardingModelSync, record map[string]any, models []string) ForwardingModelSync {
	credentials := record["credentials"].(map[string]any)
	mapping, _ := credentials["model_mapping"].(map[string]any)
	configured := make(map[string]bool)
	for _, model := range *result.MediaModels {
		configured[model] = true
		if target := safeString(mapping, model); target != "" {
			configured[target] = true
		}
	}
	for _, model := range models {
		if !configured[model] {
			result.MediaNeedsProtocol++
		}
	}
	return result
}

func (s *PlatformService) fetchForwardingCatalog(ctx context.Context, site Site, baseURL, key, platform string) ([]string, error) {
	guard := site.GuardProbe(APIKeyProbeOptions{})
	skipTLS := site.SkipTLSVerify || (site.Session != nil && site.Session.InsecureSkipTLS)
	options := requestOptions{Context: ctx, Availability: guard.availability, AccessToken: key, InsecureSkipTLS: skipTLS, NoRedirect: true}
	endpoint := apiProbeURL(baseURL, "/v1/models")
	discover := func(endpoint string, opts requestOptions, gemini bool) ([]string, error) {
		response, err := s.httpClient.requestJSON(endpoint, opts)
		if err != nil {
			return nil, err
		}
		entries := dataArray(response.Payload)
		if len(entries) == 0 {
			record, _ := response.Payload.(map[string]any)
			entries, _ = record["models"].([]any)
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			item, _ := entry.(map[string]any)
			model, _ := entry.(string)
			if item != nil {
				model = safeString(item, "id")
				if model == "" {
					model = safeString(item, "name")
				}
			}
			model = strings.TrimSpace(model)
			if gemini {
				model = strings.TrimPrefix(model, "models/")
			}
			if model != "" && len(model) <= 256 && !strings.ContainsAny(model, "\r\n\x00") && !strings.HasSuffix(model, "*") {
				seen[model] = true
			}
		}
		models := slices.Sorted(maps.Keys(seen))
		if len(models) > 5000 {
			return nil, ModelSettingsError("上游返回的模型数量超过 5000")
		}
		return models, nil
	}
	models, err := discover(endpoint, options, false)
	var requestErr *RequestError
	canTryNative := err == nil || (errors.As(err, &requestErr) &&
		(requestErr.HTTPStatus == 400 || requestErr.HTTPStatus == 401 || requestErr.HTTPStatus == 403 || requestErr.HTTPStatus == 404 || requestErr.HTTPStatus == 405))
	if len(models) == 0 && canTryNative {
		options.AccessToken = ""
		switch platform {
		case "anthropic":
			options.Headers = http.Header{"X-Api-Key": {key}, "Anthropic-Version": {"2023-06-01"}}
			models, err = discover(endpoint, options, false)
		case "gemini":
			options.Headers = http.Header{"X-Goog-Api-Key": {key}}
			models, err = discover(MonitorAPIBase(baseURL)+"/v1beta/models", options, true)
		}
	}
	if errors.Is(err, ErrSiteDisabled) {
		return nil, err
	}
	if err != nil {
		return nil, ModelSettingsError(securityRequestError("读取上游模型目录失败", err).Error())
	}
	if len(models) == 0 {
		return nil, ModelSettingsError("上游没有返回可同步的模型")
	}
	return models, nil
}
