package my_sites

import (
	"context"
	"strconv"
	"strings"
	"time"

	"transithub/backend/internal/modules/upstream"
)

// Deliberately exclude credentials and raw configuration from the picker.
type bindingKeyOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	GroupID      string `json:"groupId"`
	GroupName    string `json:"groupName"`
	Status       string `json:"status"`
	Unavailable  string `json:"unavailable,omitempty"`
	ConfirmGroup bool   `json:"confirmGroup,omitempty"`
}

func bindingOption(site *upstream.Site, record map[string]any) bindingKeyOption {
	entry := safeKeyEntry(site, record)
	option := bindingKeyOption{ID: entry.ID, Name: entry.Name, GroupID: entry.GroupID, GroupName: entry.GroupName, Status: entry.Status}
	expires, _ := time.Parse(time.RFC3339Nano, keyString(record["expires_at"]))
	if seconds, ok := record["expired_time"].(float64); ok && seconds > 0 {
		expires = time.Unix(int64(seconds), 0)
	}
	_, modern := record["group_config"]
	_, legacy := record["group"]
	option.ConfirmGroup = site.Platform == upstream.PlatformNewAPI && modern && !legacy
	switch strings.ToLower(entry.Status) {
	case "1", "active", "enabled", "":
	default:
		option.Unavailable = "已停用或失效"
	}
	if !expires.IsZero() && !expires.After(time.Now()) {
		option.Unavailable = "已过期"
	}
	for _, field := range []string{"quota", "remain_quota"} {
		if remaining, ok := entry.Remaining[field]; ok && remaining <= 0 {
			option.Unavailable = "额度已用完"
		}
	}
	if entry.GroupID == "" && !option.ConfirmGroup {
		option.Unavailable = "缺少所属分组"
	}
	return option
}

func (m *KeyManagement) bindSelected(ctx context.Context, uid string, state *State, site *upstream.Site, req RealBindRequest) (RealConnectResponse, error) {
	keyID := strings.TrimSpace(req.UpstreamKeyID)
	number, err := strconv.ParseUint(keyID, 10, 64)
	if err != nil || number == 0 || strconv.FormatUint(number, 10) != keyID || site.Session == nil {
		return RealConnectResponse{}, requestError(ErrorRequest)
	}
	groups := uniqueStrings(req.OwnGroupIDs)
	if len(groups) != 1 {
		return RealConnectResponse{}, requestError("使用已有 Key 创建账号时请选择一个自有分组，创建后可复用账号添加分组")
	}
	if req.PendingKey != nil && (req.PendingKey.TokenID != keyID || req.PendingKey.OwnGroupID != groups[0] || strings.TrimSpace(req.PendingKey.Key) == "") {
		return RealConnectResponse{}, requestError("填写的 Key 与当前选择不一致，请重新填写")
	}
	for _, group := range site.Metrics.Groups {
		if group.ID != req.UpstreamGroupID {
			continue
		}
		groupType, _ := resolveGroupInfo(site.Metrics.Groups, group.ID)
		if groupType == "" || strings.Contains(groupType, ",") {
			groupType = normalizeConnectionGroupType(req.GroupType)
		}
		if group.Status == "inactive" || groupType == "" && site.Platform != upstream.PlatformNewAPI {
			return RealConnectResponse{}, requestError(ErrorInvalidGroup)
		}
		input := RealConnectRequest{
			UpstreamSiteID: site.ID, UpstreamGroupID: group.ID, UpstreamGroupName: group.Name, OwnGroupIDs: groups,
			TestModelID: req.TestModelID, AllowWhenUpstreamRateGteOwn: req.AllowWhenUpstreamRateGteOwn,
			selectedKeyID: keyID, confirmKeyGroup: req.ConfirmKeyGroup, PendingKey: req.PendingKey,
		}
		return m.connectManaged(ctx, uid, state, site, input, groupType, group.Name)
	}
	return RealConnectResponse{}, requestError("上游分组已变化，请刷新站点后重试")
}

func (m *KeyManagement) selectedKey(ctx context.Context, site *upstream.Site, req RealConnectRequest, operation string, supplied *PendingKeyInput) (string, error) {
	var reserved bool
	err := m.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM managed_binding_progress
        WHERE user_id=$1 AND workspace_id=$2 AND site_id=$3 AND key_id=$4 AND operation_id<>$5 AND step NOT IN ('','done'))`,
		site.UserID, site.AdminAccountID, site.ID, req.selectedKeyID, operation).Scan(&reserved)
	if err != nil {
		return "", err
	}
	if reserved {
		return "", requestError("此 Key 正在用于其他对接，请选择另一把 Key")
	}
	record, _, err := m.platform.ReadSecurityKey(ctx, *site.Session, req.selectedKeyID)
	if err != nil && supplied != nil {
		// Some providers only expose the masked record in the authenticated list.
		if rows, listErr := m.platform.SecurityKeys(ctx, *site.Session); listErr == nil {
			for _, row := range rows {
				if upstream.SecurityKeyID(row) == req.selectedKeyID {
					record, err = row, nil
					break
				}
			}
		}
	}
	if err != nil {
		return "", requestError("无法回读所选 Key，请刷新列表并检查上游登录状态")
	}
	option := bindingOption(site, record)
	if option.Unavailable != "" {
		return "", requestError("所选 Key " + option.Unavailable)
	}
	if option.ConfirmGroup && !req.confirmKeyGroup {
		return "", requestError("上游使用分组预设，请核对所选 Key 的实际分组")
	}
	if !upstream.SecurityKeyGroupMatches(site.Platform, record, req.UpstreamGroupID) {
		return "", requestError("上游 Key 不属于所选分组，请刷新列表")
	}
	return m.bindingSecret(ctx, site, option.ID, option.Name, req.UpstreamGroupID, record, supplied)
}
