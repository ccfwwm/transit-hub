package upstream

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// VerifyCleanupForwardingTarget verifies the current target against the stored binding.
func (s *PlatformService) VerifyCleanupForwardingTarget(ctx context.Context, session Session, id, key, baseURL, name string) error {
	switch session.Platform {
	case PlatformSub2API:
		account, err := s.FetchForwardingAccount(ctx, session, id)
		if err != nil {
			return err
		}
		if SameMonitorKey(PlatformNewAPI, key, account.APIKey) {
			return nil
		}
	case PlatformNewAPI:
		opts := newAPIRequestOptions(session)
		opts.Context = ctx
		response, err := s.httpClient.requestJSON(session.BaseURL+"/api/channel/"+url.PathEscape(id), opts)
		if err != nil {
			return err
		}
		channel := dataRecord(response.Payload)
		if groupID2(channel) == id {
			if current := safeString(channel, "key"); current != "" && !strings.Contains(current, "*") {
				if SameMonitorKey(PlatformNewAPI, key, current) {
					return nil
				}
			} else if name != "" && safeString(channel, "name") == name &&
				MonitorAPIBase(baseURL) != "" && MonitorAPIBase(safeString(channel, "base_url")) == MonitorAPIBase(baseURL) {
				// Some New API versions omit the credential from channel details.
				return nil
			}
		}
	}
	return fmt.Errorf("当前转发目标与已确认的绑定不一致")
}
