package my_sites

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"

	"transithub/backend/internal/modules/jobs"
	"transithub/backend/internal/modules/upstream"
	"transithub/backend/internal/shared/httpjson"
)

const boundKeyCleanupJob = "upstream_bound_key_cleanup"

type boundKeyCleanupItem struct {
	keyRef
	Bindings map[string]string `json:"bindings"`
}

func cleanupBindingVersion(c RealConnection) string {
	value := sha256.Sum256(encodeBindingPayload([]string{c.ID, c.AdminAccountID, c.UpstreamGroupID, c.UpstreamKey}))
	return hex.EncodeToString(value[:])
}

func boundKeyCleanupPlan(siteID string, connections []RealConnection) ([]jobs.Item, int, error) {
	byKey := make(map[string]boundKeyCleanupItem)
	bindings := 0
	for _, c := range connections {
		if c.UpstreamSiteID != siteID || c.UpstreamKeyID == "" {
			continue
		}
		item := byKey[c.UpstreamKeyID]
		if item.Bindings == nil {
			item = boundKeyCleanupItem{keyRef{siteID, c.UpstreamKeyID}, make(map[string]string)}
		}
		if !item.valid() || (c.AdminAccountID != "" && !keyIDPattern.MatchString(c.AdminAccountID)) {
			return nil, 0, fmt.Errorf("存在无法确认身份的绑定，请检查已有对接")
		}
		item.Bindings[c.ID] = cleanupBindingVersion(c)
		byKey[c.UpstreamKeyID] = item
		bindings++
	}
	items := make([]jobs.Item, 0, len(byKey))
	for _, item := range byKey {
		items = append(items, jobs.Item{ID: item.itemID(), Payload: encodeBindingPayload(item)})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, bindings, nil
}

func (k *KeySecurity) boundKeyCleanup(w http.ResponseWriter, r *http.Request) {
	m := k.sites.keyManagement
	ctx := r.Context()
	uid, aid, site := m.requestSite(w, r)
	if site == nil {
		return
	}
	connections, err := k.sites.connRepository.ListRealConnections(ctx, uid, aid)
	if err != nil {
		apiResult(w, nil, err)
		return
	}
	items, bindings, err := boundKeyCleanupPlan(site.ID, connections)
	if err != nil {
		apiResult(w, nil, err)
		return
	}
	version := rotationPlanVersion(items)
	if r.Method == http.MethodGet {
		httpjson.Write(w, http.StatusOK, map[string]any{"keys": len(items), "bindings": bindings, "version": version})
		return
	}
	var confirmation struct {
		Version string `json:"version"`
	}
	if httpjson.Decode(r, &confirmation) != nil || confirmation.Version != version || len(items) == 0 {
		httpjson.WriteError(w, http.StatusConflict, "待清理范围已变化，请重新确认")
		return
	}
	job, err := k.jobs.Submit(ctx, uid, aid, boundKeyCleanupJob, items)
	if err != nil {
		apiResult(w, nil, err)
		return
	}
	httpjson.Write(w, http.StatusAccepted, job)
}

func (k *KeySecurity) runBoundKeyCleanup(ctx context.Context, uid, aid, id string, raw json.RawMessage) (jobs.Outcome, error) {
	item := boundKeyCleanupItem{}
	if json.Unmarshal(raw, &item) != nil || !item.valid() || id != item.itemID() || len(item.Bindings) == 0 {
		return jobs.Outcome{}, fmt.Errorf("无效 Key 清理任务")
	}
	m := k.sites.keyManagement
	unlock, err := m.lockOperation(ctx, "key-security|"+item.SiteID+"|"+item.KeyID)
	if err != nil {
		return jobs.Outcome{}, err
	}
	defer unlock()

	site, err := k.ownedSite(ctx, uid, aid, item.SiteID)
	if err != nil {
		return jobs.Outcome{}, err
	}
	connections, err := k.sites.connRepository.ListRealConnections(ctx, uid, aid)
	if err != nil {
		return jobs.Outcome{}, err
	}
	var bindings []RealConnection
	var bindingIDs, targetIDs []string
	for _, c := range connections {
		if item.Bindings[c.ID] == "" && (c.UpstreamSiteID != item.SiteID || c.UpstreamKeyID != item.KeyID) {
			continue
		}
		if c.UpstreamSiteID != item.SiteID || c.UpstreamKeyID != item.KeyID || item.Bindings[c.ID] != cleanupBindingVersion(c) {
			return jobs.Outcome{}, fmt.Errorf("绑定已变更，请重新确认清理范围")
		}
		bindings = append(bindings, c)
		bindingIDs = append(bindingIDs, c.ID)
		if c.AdminAccountID != "" && !slices.Contains(targetIDs, c.AdminAccountID) {
			targetIDs = append(targetIDs, c.AdminAccountID)
		}
	}
	outcome := jobs.Outcome{Value: map[string]string{"message": "已核验绑定 Key 清理结果"}}
	if len(bindings) == 0 {
		return outcome, nil
	}
	keyMatches := []string{}
	for _, c := range bindings {
		if c.UpstreamKey != "" {
			keyMatches = append(keyMatches, connectionKeyMatch(k.sites.storageCipher, c.UpstreamKey))
		}
	}
	if err = k.checkBoundKeyCleanup(ctx, uid, aid, item.keyRef, bindingIDs, targetIDs, keyMatches); err != nil {
		return jobs.Outcome{}, err
	}

	record, _, err := k.sites.platformService.ReadSecurityKey(ctx, *site.Session, item.KeyID)
	if err != nil && !errors.Is(err, upstream.ErrSecurityKeyMissing) && !remoteNotFound(err) {
		return jobs.Outcome{}, fmt.Errorf("无法核对上游 Key，清理未开始")
	}
	if err == nil {
		secret, err := m.platform.KeySecret(ctx, *site.Session, item.KeyID, record)
		if err != nil {
			return jobs.Outcome{}, fmt.Errorf("无法核对上游 Key 的完整凭据")
		}
		for _, c := range bindings {
			if !upstream.SameMonitorKey(site.Platform, c.UpstreamKey, secret) {
				return jobs.Outcome{}, fmt.Errorf("上游 Key 与绑定凭据不一致，请先修复对接")
			}
		}
	}
	if len(targetIDs) > 0 {
		session, err := k.sites.RequireSession(ctx, uid, aid)
		if err != nil {
			return jobs.Outcome{}, fmt.Errorf("无法验证自有站管理员会话")
		}
		missingTargets := make(map[string]bool)
		for _, c := range bindings {
			if c.AdminAccountID == "" {
				continue
			}
			err = m.platform.VerifyCleanupForwardingTarget(ctx, session, c.AdminAccountID, c.UpstreamKey,
				upstream.EffectiveAPIURL(*site, c.UpstreamGroupID, c.UpstreamAPIURL), c.AdminAccountName)
			if remoteNotFound(err) {
				missingTargets[c.AdminAccountID] = true
			} else if err != nil {
				return jobs.Outcome{}, fmt.Errorf("无法核对自有转发目标 %s，请先检查对接", c.AdminAccountID)
			}
		}
		for _, id := range targetIDs {
			if missingTargets[id] {
				continue
			}
			if site.IsDisabled() {
				return jobs.Outcome{}, upstream.ErrSiteDisabled
			}
			if err = k.sites.deleteAdminRealConnectTarget(session, id); err != nil && !remoteNotFound(err) {
				return jobs.Outcome{}, fmt.Errorf("自有转发目标 %s 删除失败，请重试", id)
			}
		}
	}
	if site.IsDisabled() {
		return jobs.Outcome{}, upstream.ErrSiteDisabled
	}
	if err = m.platform.DeleteSecurityKey(ctx, *site.Session, item.KeyID); err != nil {
		return jobs.Outcome{}, fmt.Errorf("无法核验上游 Key 已删除，请重试")
	}
	m.invalidate(site)
	for _, c := range bindings {
		if err = k.removeDeletedBinding(ctx, c, "已批量删除此上游的绑定 Key 和转发目标"); err != nil {
			return jobs.Outcome{}, err
		}
	}
	return outcome, nil
}

func (k *KeySecurity) checkBoundKeyCleanup(ctx context.Context, uid, aid string, ref keyRef, bindingIDs, targetIDs, keyMatches []string) error {
	var shared, rotating bool
	err := k.db.QueryRow(ctx, `SELECT
		EXISTS(SELECT 1 FROM real_connections WHERE NOT (id=ANY($5::text[])) AND
			((upstream_site_id=$3 AND upstream_key_id=$4) OR
			  coalesce(nullif(upstream_key_fingerprint,''),upstream_key)=ANY($7::text[]) OR
			  (user_id=$1 AND workspace_admin_account_id=$2 AND admin_account_id=ANY($6::text[])))),
		EXISTS(SELECT 1 FROM key_security_rotations WHERE site_id=$3 AND $4 IN(old_key_id,new_key_id)
			AND phase NOT IN('done','cancelled'))`, uid, aid, ref.SiteID, ref.KeyID, bindingIDs, targetIDs, keyMatches).Scan(&shared, &rotating)
	if err != nil {
		return err
	}
	if shared {
		return fmt.Errorf("该 Key 或转发目标仍被其他绑定使用")
	}
	pending, err := k.sites.keyManagement.pendingKeySplit(ctx, uid, aid, ref.SiteID, ref.KeyID)
	if err != nil {
		return err
	}
	if pending || rotating {
		return fmt.Errorf("请先完成此 Key 的拆分或轮换")
	}
	return checkBindingMediaTasks(ctx, k.db, uid, aid, bindingIDs)
}

func remoteNotFound(err error) bool {
	var request *upstream.RequestError
	return errors.As(err, &request) && request.HTTPStatus == http.StatusNotFound
}

func checkBindingMediaTasks(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, uid, aid string, bindingIDs []string) error {
	var hasMediaTable bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('channel_monitor_media_tasks') IS NOT NULL`).Scan(&hasMediaTable); err != nil || !hasMediaTable {
		return err
	}
	var active bool
	err := db.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM channel_monitor_media_tasks m JOIN channel_monitor_rules r ON r.id=m.rule_id
		WHERE r.connection_id=ANY($3::text[]) AND r.user_id=$1 AND r.admin_account_id=$2
			AND m.status IN('submitting','pending','unknown') AND m.created_at>now()-interval '60 minutes')`,
		uid, aid, bindingIDs).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return fmt.Errorf("绑定仍有进行中的媒体检测，请等待任务结束后重试")
	}
	return nil
}

func (k *KeySecurity) hasBoundKeyCleanup(ctx context.Context, c RealConnection) (bool, error) {
	if k.sites.keyManagement == nil {
		return false, nil
	}
	var pending bool
	err := k.db.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM operation_items i JOIN operation_jobs j ON j.id=i.job_id
		WHERE j.user_id=$1 AND j.admin_account_id=$2 AND j.kind=$3 AND i.id=$4
		  AND (i.payload->'bindings') ? $5 AND i.status IN('queued','waiting','running','failed'))`,
		c.UserID, c.WorkspaceAdminAccountID, boundKeyCleanupJob, (keyRef{c.UpstreamSiteID, c.UpstreamKeyID}).itemID(), c.ID).Scan(&pending)
	return pending, err
}
