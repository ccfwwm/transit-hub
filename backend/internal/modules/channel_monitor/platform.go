package channel_monitor

import (
	"context"

	"transithub/backend/internal/modules/my_sites"
	"transithub/backend/internal/modules/upstream"
)

type PlatformAdapter struct {
	platform *upstream.PlatformService
}

func NewPlatformAdapter(platform *upstream.PlatformService) PlatformAdapter {
	return PlatformAdapter{platform: platform}
}

func (a PlatformAdapter) FetchKeyModels(ctx context.Context, site upstream.Site, conn my_sites.RealConnection) ([]string, error) {
	return a.platform.FetchAPIKeyModelIDs(ctx, site.GuardProbe(upstream.APIKeyProbeOptions{BaseURL: upstream.EffectiveAPIURL(site, conn.UpstreamGroupID, conn.UpstreamAPIURL), APIKey: conn.UpstreamKey, InsecureSkipTLS: site.SkipTLSVerify || (site.Session != nil && site.Session.InsecureSkipTLS)}))
}

func (a PlatformAdapter) ProbeUpstreamConnection(ctx context.Context, site upstream.Site, connection my_sites.RealConnection, options AccountTestOptions) (AccountTestResult, error) {
	apiURL := options.APIURL
	if apiURL == "" {
		apiURL = upstream.EffectiveAPIURL(site, connection.UpstreamGroupID, connection.UpstreamAPIURL)
	}
	result, err := a.platform.ProbeAPIKey(ctx, site.GuardProbe(upstream.APIKeyProbeOptions{
		Recover:         options.Recover,
		IdempotencyKey:  options.IdempotencyKey,
		BaseURL:         apiURL,
		APIKey:          connection.UpstreamKey,
		Platform:        connection.GroupType,
		ModelID:         options.ModelID,
		Prompt:          options.Prompt,
		Mode:            options.Mode,
		Size:            options.Size,
		Seconds:         options.Seconds,
		TaskID:          options.TaskID,
		Adapter:         options.Adapter,
		PresetModel:     options.PresetModel,
		InsecureSkipTLS: site.SkipTLSVerify || (site.Session != nil && site.Session.InsecureSkipTLS),
	}))
	if err != nil {
		return AccountTestResult{
			Inconclusive: result.Inconclusive}, err
	}
	return AccountTestResult{
		Inconclusive: result.Inconclusive,
		Success:      result.Success,
		Message:      result.Message,
		LatencyMS:    result.LatencyMS,
		Model:        result.Model,
		Pending:      result.Pending,
		TaskID:       result.TaskID,
		Uncertain:    result.Uncertain,
	}, nil
}

func (a PlatformAdapter) SetSub2APIAdminAccountSchedulable(session upstream.Session, accountID string, schedulable bool) error {
	return a.platform.SetSub2APIAdminAccountSchedulable(session, accountID, schedulable)
}

func (a PlatformAdapter) ListSub2APIAdminAccounts(session upstream.Session) ([]AdminAccountStatus, error) {
	accounts, err := a.platform.ListSub2APIAdminAccounts(session)
	if err != nil {
		return nil, err
	}
	statuses := make([]AdminAccountStatus, 0, len(accounts))
	for _, account := range accounts {
		statuses = append(statuses, AdminAccountStatus{
			Platform:       account.Platform,
			Type:           account.Type,
			GroupIDs:       account.GroupIDs,
			ID:             account.ID,
			Name:           account.Name,
			Schedulable:    account.Schedulable,
			RateMultiplier: account.RateMultiplier,
			Priority:       account.Priority,
		})
	}
	return statuses, nil
}

func (a PlatformAdapter) UpdateSub2APIAdminAccountPriority(session upstream.Session, accountID string, priority int) error {
	return a.platform.UpdateSub2APIAdminAccountPriority(session, accountID, priority)
}
