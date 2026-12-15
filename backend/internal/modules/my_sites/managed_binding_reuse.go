package my_sites

import (
	"context"
	"slices"
	"strings"

	"transithub/backend/internal/modules/upstream"
)

// Reuse adds memberships to one existing forwarding account. Only the own
// site's admin API is needed, including when the upstream hides its Key.
func (m *KeyManagement) reuseManagedAccount(ctx context.Context, session upstream.Session, conn RealConnection, requested []string) (RealConnection, error) {
	uid, aid := conn.UserID, conn.WorkspaceAdminAccountID
	if conn.AdminAccountID == "" || conn.UpstreamKeyID == "" || conn.UpstreamGroupID == "" {
		return RealConnection{}, requestError("请选择已对接的转发账号")
	}
	unlockGroup, err := m.lockBindingGroup(ctx, uid, aid, conn.UpstreamSiteID, conn.UpstreamGroupID)
	if err != nil {
		return RealConnection{}, requestError("该上游分组正在对接，请稍后重试")
	}
	defer unlockGroup()
	unlock, err := m.lockBindingMutation(ctx, conn)
	if err != nil {
		return RealConnection{}, requestError(err.Error())
	}
	defer unlock()
	fresh, err := m.sites.connRepository.GetRealConnection(ctx, conn.ID, uid, aid)
	if err != nil || fresh == nil || fresh.AdminAccountID != conn.AdminAccountID || fresh.UpstreamKeyID != conn.UpstreamKeyID ||
		fresh.UpstreamSiteID != conn.UpstreamSiteID || fresh.UpstreamGroupID != conn.UpstreamGroupID {
		return RealConnection{}, requestError("绑定已变化，请刷新重试")
	}
	conn = *fresh
	site, err := m.sites.upstreamLookup.GetSite(ctx, conn.UpstreamSiteID)
	if err != nil || site == nil || site.UserID != uid || site.AdminAccountID != aid {
		return RealConnection{}, requestError(ErrorRequest)
	}
	if site.IsDisabled() {
		return RealConnection{}, upstream.ErrSiteDisabled
	}
	for _, group := range site.Metrics.Groups {
		if group.ID == conn.UpstreamGroupID && group.Status == "inactive" {
			return RealConnection{}, requestError("上游分组已停用")
		}
	}

	own, err := m.platform.FetchAdminAllGroups(session)
	if err != nil {
		return RealConnection{}, err
	}
	labels := make(map[string]string, len(own))
	byID := make(map[string]upstream.AdminGroupInfo, len(own))
	for _, group := range own {
		byID[group.ID] = group
		labels[group.ID] = strings.TrimSpace(group.Name)
	}
	account, err := m.platform.FetchForwardingAccountDetail(ctx, session, conn.AdminAccountID)
	if err != nil {
		return RealConnection{}, requestError("无法读取转发账号，请检查自有站账号和权限")
	}
	base := upstream.MonitorAPIBase(upstream.EffectiveAPIURL(*site, conn.UpstreamGroupID, conn.UpstreamAPIURL))
	if account.Type != "apikey" || base == "" || upstream.MonitorAPIBase(account.BaseURL) != base ||
		(account.APIKey != "" && !strings.Contains(account.APIKey, "*") && !upstream.SameMonitorKey(site.Platform, account.APIKey, conn.UpstreamKey)) {
		return RealConnection{}, requestError("转发账号与已有对接不一致，请核对账号类型、API 地址和 Key")
	}
	for _, id := range requested {
		if labels[id] == "" {
			return RealConnection{}, requestError(ErrorInvalidGroup)
		}
		group := byID[id]
		if group.Status == "inactive" {
			return RealConnection{}, requestError("自有分组已停用，请重新选择")
		}
		platform := normalizeConnectionGroupType(group.Platform)
		if platform != "" && platform != "composite" && platform != normalizeConnectionGroupType(account.Platform) {
			return RealConnection{}, requestError("自有分组与转发账号平台不匹配，请选择同平台或混合分组")
		}
	}

	groups := uniqueStrings(slices.Concat(conn.OwnGroupIDs, account.GroupIDs, requested))
	operations, err := m.checkReuseTargets(ctx, conn, groups)
	if err != nil {
		return RealConnection{}, err
	}
	if err = m.writeManagedAccountGroups(ctx, session, account, groups); err != nil {
		return RealConnection{}, requestError("自有站分组更新或回读失败，请刷新后重试")
	}
	conn.OwnGroupIDs = groups
	if err = m.commitReusedGroups(ctx, conn, labels, operations); err != nil {
		return RealConnection{}, requestError("自有站已关联，本地分组同步失败，请重新提交复用")
	}
	m.invalidate(site)
	m.sites.membershipChanged(ctx, conn, groups)
	return conn, nil
}

func (m *KeyManagement) checkReuseTargets(ctx context.Context, conn RealConnection, groups []string) ([]string, error) {
	uid, aid := conn.UserID, conn.WorkspaceAdminAccountID
	connections, err := m.sites.connRepository.ListRealConnections(ctx, uid, aid)
	if err != nil {
		return nil, err
	}
	occupied := make(map[string]bool)
	for _, other := range connections {
		if other.ID == conn.ID || other.UpstreamSiteID != conn.UpstreamSiteID || other.UpstreamGroupID != conn.UpstreamGroupID {
			continue
		}
		for _, id := range other.OwnGroupIDs {
			occupied[id] = true
		}
	}
	var operations []string
	for _, id := range groups {
		if slices.Contains(conn.OwnGroupIDs, id) {
			continue
		}
		if occupied[id] {
			return nil, requestError("自有分组已对接此上游分组的其他账号，请刷新后重新选择")
		}
		operations = append(operations, managedConnectionID(uid, aid, conn.UpstreamSiteID, conn.UpstreamGroupID, id))
	}
	var pending bool
	err = m.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM managed_binding_progress
		WHERE user_id=$1 AND workspace_id=$2 AND site_id=$3 AND operation_id=ANY($4::text[])
		AND step NOT IN ('','done') AND (step <> 'creating' OR account_id <> ''))`,
		uid, aid, conn.UpstreamSiteID, operations).Scan(&pending)
	if err != nil {
		return nil, err
	}
	if pending {
		return nil, requestError("目标分组有待完成的转发账号，请先处理原对接")
	}
	return operations, nil
}

func (m *KeyManagement) commitReusedGroups(ctx context.Context, conn RealConnection, labels map[string]string, operations []string) error {
	tx, err := m.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	uid, aid := conn.UserID, conn.WorkspaceAdminAccountID
	var mappings []GroupMapping
	if err = tx.QueryRow(ctx, `SELECT mappings FROM my_site_states WHERE user_id=$1 AND admin_account_id=$2 FOR UPDATE`, uid, aid).Scan(&mappings); err != nil {
		return err
	}
	target := UpstreamGroupRef{SiteID: conn.UpstreamSiteID, GroupName: conn.UpstreamGroupName}
	mappings = appendUpstreamMappings(mappings, conn.OwnGroupIDs, labels, target)
	if _, err = tx.Exec(ctx, `UPDATE my_site_states SET mappings=$3,updated_at=now() WHERE user_id=$1 AND admin_account_id=$2`, uid, aid, mappings); err != nil {
		return err
	}
	var updated string
	if err = tx.QueryRow(ctx, `UPDATE real_connections SET own_group_ids=$4 WHERE user_id=$1 AND workspace_admin_account_id=$2
		AND id=$3 AND admin_account_id=$5 AND upstream_key_id=$6 RETURNING id`, uid, aid, conn.ID, conn.OwnGroupIDs, conn.AdminAccountID, conn.UpstreamKeyID).Scan(&updated); err != nil {
		return err
	}
	// Split jobs share the connection ID with creation. Completed jobs must
	// not supply a previous account ID when a new split chooses its children.
	if len(operations) > 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM managed_binding_progress WHERE user_id=$1 AND workspace_id=$2
			AND operation_id=$3 AND step='done'`, uid, aid, conn.ID); err != nil {
			return err
		}
	}
	// Release unfinished Key reservations only for targets covered by this
	// account. The previously created upstream Keys remain in the inventory.
	if _, err = tx.Exec(ctx, `DELETE FROM managed_binding_progress WHERE user_id=$1 AND workspace_id=$2 AND site_id=$3
		AND operation_id=ANY($4::text[]) AND step IN ('','creating') AND account_id=''`, uid, aid, conn.UpstreamSiteID, operations); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
