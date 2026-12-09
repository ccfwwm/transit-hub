package upstream

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"

	"transithub/backend/internal/shared/authctx"
	"transithub/backend/internal/shared/httpjson"
)

var ErrSiteDisabled = errors.New("上游已禁用，请先启用")

type siteAvailability struct {
	sync.Mutex
	disabled bool
	syncing  atomic.Int32
	lifetime context.Context
	cancel   context.CancelFunc
}

func newSiteAvailability(disabled bool) *siteAvailability {
	lifetime, cancel := context.WithCancel(context.Background())
	if disabled {
		cancel()
	}
	return &siteAvailability{disabled: disabled, lifetime: lifetime, cancel: cancel}
}

// Tie each request to the site's current enabled period. Disabling cancels
// existing requests and blocks new requests using older site snapshots.
func (a *siteAvailability) requestContext(ctx context.Context) (context.Context, func(), error) {
	if a == nil {
		return ctx, func() {}, nil
	}
	a.Lock()
	defer a.Unlock()
	if a.disabled {
		return nil, nil, ErrSiteDisabled
	}
	requestCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.lifetime, cancel)
	return requestCtx, func() { stop(); cancel() }, nil
}

func (site Site) IsDisabled() bool {
	if site.availability != nil {
		site.availability.Lock()
		disabled := site.availability.disabled
		site.availability.Unlock()
		return disabled
	}
	return site.Settings.Disabled
}

func (site Site) GuardProbe(options APIKeyProbeOptions) APIKeyProbeOptions {
	options.availability = site.availability
	options.siteDisabled = site.Settings.Disabled && site.availability == nil
	return options
}

func (s *Service) trackSiteAvailability(site *Site) {
	if site == nil {
		return
	}
	value, found := s.disabledSites.Load(site.ID)
	if !found {
		value, _ = s.disabledSites.LoadOrStore(site.ID, newSiteAvailability(site.Settings.Disabled))
	}
	gate := value.(*siteAvailability)
	gate.Lock()
	site.Settings.Disabled = gate.disabled
	gate.Unlock()
	site.availability = gate
	if site.Session != nil {
		session := *site.Session
		session.availability = gate
		site.Session = &session
	}
}

func (s *Service) cachedSites(ctx context.Context, uid string) ([]*Site, error) {
	sites, err := s.cache.ListByUser(ctx, uid)
	for _, site := range sites {
		s.trackSiteAvailability(site)
	}
	return sites, err
}

func (r *Repository) SetSiteDisabled(ctx context.Context, uid, aid, id string, disabled bool) error {
	result, err := r.db.Exec(ctx, `UPDATE upstream_sites
		SET settings=jsonb_set(CASE WHEN jsonb_typeof(settings)='object' THEN settings ELSE '{}'::jsonb END, '{disabled}', to_jsonb($4::boolean), true), updated_at=now()
		WHERE id=$1 AND user_id=$2 AND admin_account_id=$3`, id, uid, aid, disabled)
	if err == nil && result.RowsAffected() != 1 {
		return newRequestError(ErrorNotFound, "")
	}
	return err
}

func (s *Service) setSiteDisabled(ctx context.Context, uid, aid, id string, disabled bool) (Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	site, err := s.GetSite(ctx, id)
	if err != nil {
		return Response{}, err
	}
	if site == nil || site.UserID != uid || site.AdminAccountID != aid {
		return Response{}, newRequestError(ErrorNotFound, "")
	}
	if site.IsDisabled() == disabled {
		return toResponse(site), nil
	}
	gateValue, _ := s.disabledSites.Load(id)
	gate := gateValue.(*siteAvailability)
	gate.Lock()
	if s.repository != nil {
		if err := s.repository.SetSiteDisabled(ctx, uid, aid, id, disabled); err != nil {
			gate.Unlock()
			return Response{}, err
		}
	}
	gate.disabled = disabled
	if disabled {
		gate.cancel()
	} else {
		gate.lifetime, gate.cancel = context.WithCancel(context.Background())
	}
	gate.Unlock()
	site.Settings.Disabled = disabled
	s.scheduleSyncLocked(id, site)
	return toResponse(site), nil
}

func (h *Handler) siteAvailability(w http.ResponseWriter, r *http.Request) {
	uid, ok := authctx.UserID(r.Context())
	if !ok {
		httpjson.WriteError(w, http.StatusUnauthorized, "auth.errors.unauthorized")
		return
	}
	aid, err := h.requireWorkspace(r.Context(), uid)
	if err != nil {
		writeWorkspaceError(w, err)
		return
	}
	var body struct {
		Disabled *bool `json:"disabled"`
	}
	if httpjson.Decode(r, &body) != nil || body.Disabled == nil {
		httpjson.WriteError(w, http.StatusBadRequest, "请选择启用或禁用")
		return
	}
	result, err := h.service.setSiteDisabled(r.Context(), uid, aid, r.PathValue("id"), *body.Disabled)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, result)
}
