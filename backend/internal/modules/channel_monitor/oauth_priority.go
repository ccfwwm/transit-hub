package channel_monitor

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
	"transithub/backend/internal/modules/upstream"
)

const (
	sub2APIDefaultPriority = 50
	// Forwarding accounts are ranked from 1 by priorityPlanForGroup.
	openAIOAuthPriority = 0
)

func openAIOAuthAccounts(accounts map[string]AdminAccountStatus) []OAuthAccount {
	var result []OAuthAccount
	for id, account := range accounts {
		if account.Platform != "openai" || account.Type != "oauth" {
			continue
		}
		var groups []string
		for _, raw := range account.GroupIDs {
			if group := strings.TrimSpace(raw); group != "" && !containsString(groups, group) {
				groups = append(groups, group)
			}
		}
		if len(groups) == 0 {
			continue
		}
		result = append(result, OAuthAccount{
			ID: id, GroupIDs: groups, Priority: account.Priority, Schedulable: account.Schedulable,
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func oauthAccountsInGroup(accounts []OAuthAccount, groupID string) []OAuthAccount {
	if groupID == "" {
		return accounts
	}
	var result []OAuthAccount
	for _, account := range accounts {
		if containsString(account.GroupIDs, groupID) {
			result = append(result, account)
		}
	}
	return result
}

func needsOAuthPrioritySync(accounts []OAuthAccount) bool {
	for _, account := range accounts {
		if account.Priority != nil && *account.Priority == sub2APIDefaultPriority {
			return true
		}
	}
	return false
}

// Manual imports wait for the same per-workspace operation as the background
// refresh. Neither caller owns the lifetime of the shared operation.
func (s *Service) startOAuthPrioritySync(uid, aid string) <-chan singleflight.Result {
	return s.oauthSyncs.DoChan(workspaceKey(uid, aid), func() (any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		err := s.syncOAuthPriorities(ctx, uid, aid)
		if err != nil {
			log.Printf("[oauth-priority] workspace=%s: %v", aid, err)
		}
		return nil, err
	})
}

func (s *Service) syncOAuthPriorities(ctx context.Context, uid, aid string) error {
	if s.shadowAutomation {
		return nil
	}
	state, err := s.workspaceState(ctx, uid, aid)
	if err != nil || state == nil || state.Session.Platform != upstream.PlatformSub2API {
		return fmt.Errorf("无法读取 OAuth 账号所属的自有站")
	}
	// Recheck live membership and custom ranks before acting on a cached snapshot.
	s.invalidateAccountCache(uid, aid)
	accounts := s.adminAccountsByID(state)
	if accounts == nil {
		return fmt.Errorf("无法读取自有站的 OAuth 账号优先级")
	}
	defer s.invalidateAccountCache(uid, aid)
	var failed []string
	for _, account := range openAIOAuthAccounts(accounts) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if account.Priority == nil || *account.Priority != sub2APIDefaultPriority {
			continue
		}
		// Priority belongs to the account, so a single write covers all groups.
		if err := s.platform.UpdateSub2APIAdminAccountPriority(state.Session, account.ID, openAIOAuthPriority); err != nil {
			failed = append(failed, account.ID)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("OAuth 账号 %s 优先级写入或回读失败，后台将重试", strings.Join(failed, "、"))
	}
	return nil
}
