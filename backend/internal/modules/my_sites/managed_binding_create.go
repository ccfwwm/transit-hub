package my_sites

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"transithub/backend/internal/modules/upstream"
)

func (m *KeyManagement) connectManaged(ctx context.Context, uid string, state *State, site *upstream.Site, req RealConnectRequest, groupType, groupName string) (RealConnectResponse, error) {
	aid := state.AdminAccountID
	groups := uniqueStrings(req.OwnGroupIDs)
	if len(groups) == 0 || len(groups) > 30 {
		return RealConnectResponse{}, fmt.Errorf("请选择 1 至 30 个自有分组")
	}
	unlock, err := m.lockBindingGroup(ctx, uid, aid, site.ID, req.UpstreamGroupID)
	if err != nil {
		return RealConnectResponse{}, err
	}
	defer unlock()
	if req.selectedKeyID != "" {
		unlockKey, err := m.lockOperation(ctx, "key-security|"+site.ID+"|"+req.selectedKeyID)
		if err != nil {
			return RealConnectResponse{}, requestError("该 Key 正在处理，请稍后重试")
		}
		defer unlockKey()
	}
	existing, err := m.sites.connRepository.ListRealConnections(ctx, uid, aid)
	if err != nil {
		return RealConnectResponse{}, err
	}
	own, err := m.platform.FetchAdminAllGroups(state.Session)
	if err != nil {
		return RealConnectResponse{}, err
	}
	ownByID := make(map[string]upstream.AdminGroupInfo, len(own))
	for _, group := range own {
		ownByID[group.ID] = group
	}
	for _, id := range groups {
		_, parseErr := strconv.Atoi(id)
		if parseErr != nil || ownByID[id].Name == "" {
			return RealConnectResponse{}, fmt.Errorf("自有分组 %s 不存在", id)
		}
		if ownByID[id].Status == "inactive" {
			return RealConnectResponse{}, fmt.Errorf("自有分组 %q 已停用", ownByID[id].Name)
		}
	}
	slugs, err := m.siteSlugs(ctx, uid, aid)
	if err != nil {
		return RealConnectResponse{}, err
	}
	slug := slugs[site.ID]
	if slug == "" {
		slug = bindingSlug(site.BaseURL)
	}
	rate := managedRate(site, req.UpstreamGroupID)
	if rate == nil && req.selectedKeyID == "" {
		return RealConnectResponse{}, requestError("缺少上游分组倍率，请刷新分组或使用已有 Key")
	}
	initializations := []bindingNameRow{}
	orderedBindings(existing)
	for _, conn := range existing {
		if conn.AdminAccountID == "" || conn.UpstreamKeyID == "" || conn.UpstreamSiteID != site.ID {
			continue
		}
		for _, group := range conn.OwnGroupIDs {
			initializations = append(initializations, bindingNameRow{ConnectionID: conn.ID, GroupID: group, Slug: slug})
		}
	}
	if _, err = m.reserveBindingNames(ctx, uid, aid, initializations); err != nil {
		return RealConnectResponse{}, err
	}
	defer m.invalidate(site)
	response := RealConnectResponse{Connections: []RealConnection{}}
	for _, groupID := range groups {
		conn, err := m.connectManagedGroup(ctx, uid, state, site, req, groupType, groupName, ownByID[groupID], slug, rate, existing)
		if err != nil {
			if len(response.Connections) > 0 {
				return response, fmt.Errorf("已完成 %d 个分组，剩余分组可重试: %w", len(response.Connections), err)
			}
			return response, err
		}
		response.Connections = append(response.Connections, conn)
	}
	response.Connection = response.Connections[0]
	return response, nil
}

// Sub2API dispatches concrete groups to their own account platform. Composite
// groups select a platform per request, so their account uses the upstream type.
func forwardingAccountPlatform(upstreamType, ownType string) string {
	switch platform := normalizeConnectionGroupType(ownType); platform {
	case "", "composite":
		return upstreamType
	default:
		return platform
	}
}

func managedConnectionID(uid, aid, siteID, upstreamGroup, group string) string {
	hash := sha256.Sum256([]byte(uid + "\x00" + aid + "\x00" + siteID + "\x00" + upstreamGroup + "\x00" + group))
	return fmt.Sprintf("mk-%x", hash[:16])
}

func (m *KeyManagement) connectManagedGroup(ctx context.Context, uid string, state *State, site *upstream.Site, req RealConnectRequest, upstreamType, groupName string, ownGroup upstream.AdminGroupInfo, slug string, rate *float64, existing []RealConnection) (RealConnection, error) {
	aid := state.AdminAccountID
	group, label := ownGroup.ID, ownGroup.Name
	id := managedConnectionID(uid, aid, site.ID, req.UpstreamGroupID, group)
	for _, c := range existing {
		if req.selectedKeyID != "" && c.UpstreamSiteID == site.ID && c.UpstreamKeyID == req.selectedKeyID &&
			(c.UpstreamGroupID != req.UpstreamGroupID || !slices.Contains(c.OwnGroupIDs, group)) {
			return RealConnection{}, requestError("此 Key 已关联，请选择“复用已有转发账号”或更换 Key")
		}
		if c.UpstreamSiteID != site.ID || c.UpstreamGroupID != req.UpstreamGroupID || !slices.Contains(c.OwnGroupIDs, group) {
			continue
		}
		if req.selectedKeyID != "" && c.UpstreamKeyID != req.selectedKeyID {
			return RealConnection{}, requestError("该自有分组已对接此上游分组")
		}
		if len(c.OwnGroupIDs) != 1 {
			return RealConnection{}, requestError("该自有分组已有共享对接，请先在 Key 管理中拆分")
		}
		if c.AdminAccountID == "" || c.UpstreamKeyID == "" {
			return RealConnection{}, requestError("该自有分组已有 Key 关联，请在绑定列表中处理")
		}
		if c.ID == id {
			keyID, accountID, step, err := m.progress(ctx, uid, aid, id, site.ID, group)
			if err != nil {
				return c, err
			}
			if step == "ready" && c.UpstreamKeyID == keyID && c.AdminAccountID == accountID {
				err = m.finishManagedGroup(ctx, &c, req)
				return c, err
			}
		}
		return c, nil
	}
	names, err := m.reserveBindingNames(ctx, uid, aid, []bindingNameRow{{ConnectionID: id, GroupID: group, Slug: slug}})
	if err != nil {
		return RealConnection{}, err
	}
	accountName := func(number int) (string, error) {
		if rate == nil {
			return fmt.Sprintf("%s-%s-manual-%03d", slug, managedGroupName(label), number), nil
		}
		return managedBindingName(slug, label, rate, number, site.Platform)
	}
	name, err := accountName(names[0].Number)
	if err != nil {
		return RealConnection{}, err
	}
	keyID, accountID, step, err := m.progress(ctx, uid, aid, id, site.ID, group)
	if err != nil {
		return RealConnection{}, err
	}
	if step != "creating" && keyID != "" && req.selectedKeyID != "" && keyID != req.selectedKeyID {
		return RealConnection{}, requestError("该分组已有待完成的 Key，请选择原 Key 继续对接")
	}
	if step == "selected" && req.selectedKeyID == "" {
		return RealConnection{}, requestError("请从“使用已有 Key”中选择上次的 Key 继续对接")
	}
	if step == "" {
		var keys []map[string]any
		if req.selectedKeyID == "" {
			keys, err = m.platform.SecurityKeys(ctx, *site.Session)
			if err != nil {
				return RealConnection{}, requestError("无法读取上游 Key 列表，请检查站点登录状态")
			}
		}
		accounts, err := m.platform.ListSub2APIAdminAccounts(state.Session)
		if err != nil {
			return RealConnection{}, err
		}
		for retries := 0; nameCollision(keys, accounts, name, "", ""); retries++ {
			if retries == 10 {
				return RealConnection{}, fmt.Errorf("存在多个名称冲突")
			}
			number, e := m.skipOccupiedOrdinal(ctx, uid, aid, names[0])
			if e != nil {
				return RealConnection{}, e
			}
			name, e = accountName(number)
			if e != nil {
				return RealConnection{}, e
			}
		}
		if req.selectedKeyID == "" {
			if err = m.saveProgress(ctx, uid, aid, id, group, "", "", "creating"); err != nil {
				return RealConnection{}, err
			}
			step = "creating"
		}
	}
	var pending *pendingKeyError
	var supplied *PendingKeyInput
	if req.PendingKey != nil && req.PendingKey.OwnGroupID == group {
		supplied = req.PendingKey
	}
	var secret string
	nextStep := "key_ready"
	if req.selectedKeyID != "" {
		nextStep = "selected"
		keyID = req.selectedKeyID
		secret, err = m.selectedKey(ctx, site, req, id, supplied)
	} else {
		var ips []string
		ips, err = m.sites.keyIPs(ctx, uid, aid, site.ID, req.UpstreamGroupID)
		if err != nil {
			return RealConnection{}, err
		}
		var config map[string]any
		config, err = newBindingKeyConfig(site.Platform, name, req.UpstreamGroupID, ips)
		if err != nil {
			return RealConnection{}, err
		}
		keyID, secret, err = m.ensureManagedKey(ctx, site, keyID, name, req.UpstreamGroupID, config, step != "ready", supplied)
		if err != nil && step != "ready" && keyID != "" {
			if saveErr := m.saveProgress(ctx, uid, aid, id, group, keyID, accountID, step); saveErr != nil {
				return RealConnection{}, saveErr
			}
		}
	}
	if err != nil {
		if errors.As(err, &pending) {
			pending.OwnGroupID = group
		}
		return RealConnection{}, err
	}
	if step != "ready" {
		if err = m.saveProgress(ctx, uid, aid, id, group, keyID, accountID, nextStep); err != nil {
			return RealConnection{}, err
		}
	}
	base := upstream.EffectiveAPIURL(*site, req.UpstreamGroupID, "")
	groupInt, err := strconv.Atoi(group)
	if err != nil {
		return RealConnection{}, err
	}
	accountPlatform := forwardingAccountPlatform(upstreamType, ownGroup.Platform)
	payload := buildAccountPayload(accountPlatform, base, secret, []int{groupInt}, name)
	accountID, err = m.ensureManagedAccount(ctx, state.Session, accountID, name, RealConnection{}, secret, payload)
	if err != nil {
		return RealConnection{}, requestError("自有站转发账号创建或核对失败，请检查管理员权限后用原 Key 重试")
	}
	if err = m.saveProgress(ctx, uid, aid, id, group, keyID, accountID, "ready"); err != nil {
		return RealConnection{}, err
	}
	if err = m.setManagedAccountGroups(ctx, state.Session, accountID, []string{group}); err != nil {
		return RealConnection{}, err
	}
	conn := RealConnection{
		ID: id, UserID: uid, WorkspaceAdminAccountID: aid, UpstreamSiteID: site.ID, UpstreamAPIURL: base,
		UpstreamGroupID: req.UpstreamGroupID, UpstreamGroupName: groupName, UpstreamKeyID: keyID, UpstreamKey: secret,
		AdminAccountID: accountID, AdminAccountName: name, OwnGroupIDs: []string{group}, GroupType: upstreamType, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err = m.sites.connRepository.SaveRealConnection(ctx, conn); err != nil {
		return RealConnection{}, err
	}
	err = m.finishManagedGroup(ctx, &conn, req)
	return conn, err
}

func (m *KeyManagement) finishManagedGroup(ctx context.Context, conn *RealConnection, req RealConnectRequest) error {
	uid, aid, group := conn.UserID, conn.WorkspaceAdminAccountID, conn.OwnGroupIDs[0]
	if _, err := m.db.Exec(ctx, `UPDATE managed_binding_names SET applied_name=$5 WHERE user_id=$1 AND workspace_id=$2 AND connection_id=$3 AND own_group_id=$4`, uid, aid, conn.ID, group, conn.AdminAccountName); err != nil {
		return err
	}
	m.sites.addUpstreamMapping(ctx, uid, aid, conn.OwnGroupIDs, conn.UpstreamSiteID, conn.UpstreamGroupName)
	if err := m.sites.configureBindingModel(ctx, conn, req.TestModelID, req.AllowWhenUpstreamRateGteOwn); err != nil {
		return err
	}
	m.sites.membershipChanged(ctx, *conn, conn.OwnGroupIDs)
	return m.saveProgress(ctx, uid, aid, conn.ID, group, conn.UpstreamKeyID, conn.AdminAccountID, "done")
}

func (m *KeyManagement) lockBindingGroup(ctx context.Context, uid, aid, siteID, groupID string) (func(), error) {
	return m.lockOperation(ctx, "managed-create|"+uid+"|"+aid+"|"+siteID+"|"+groupID)
}

func newBindingKeyConfig(platform upstream.Platform, name, group string, ips []string) (map[string]any, error) {
	if platform == upstream.PlatformNewAPI {
		return map[string]any{"name": name, "group": group, "unlimited_quota": true, "expired_time": -1, "allow_ips": strings.Join(ips, "\n")}, nil
	}
	id, err := strconv.Atoi(group)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "group_id": id, "ip_whitelist": ips}, nil
}
