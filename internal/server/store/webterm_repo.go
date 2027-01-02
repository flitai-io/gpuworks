package store

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// WebTermRepo adapts *Store's terminal policy and audit table to webterm.Sessions
// without leaking GORM entities into webterm.
type WebTermRepo struct {
	st      *Store
	ctx     context.Context
	audit   Audit
	audited bool
	object  *AuditObject // nil: the session itself
}

// WebTermRepo returns the store-backed session repository for webterm.
func (s *Store) WebTermRepo() *WebTermRepo {
	return &WebTermRepo{st: s}
}

// BindWebTermAudit binds a caller's audit context to a store-backed
// webterm.Sessions for one terminal admission. object is what the event is
// about, nil for the session itself.
func BindWebTermAudit(ctx context.Context, by Audit, object *AuditObject) func(webterm.Sessions) webterm.Sessions {
	return func(s webterm.Sessions) webterm.Sessions {
		if repo, ok := s.(*WebTermRepo); ok {
			return &WebTermRepo{st: repo.st, ctx: ctx, audit: by, audited: true, object: object}
		}
		return s
	}
}

func (r *WebTermRepo) TerminalSettings() webterm.Settings {
	cfg := r.st.TerminalSettings()
	return webterm.Settings{
		Enabled:          cfg.Enabled,
		HostEnabled:      cfg.HostEnabled,
		ContainerEnabled: cfg.ContainerEnabled,
		AllowedCIDRs:     cfg.AllowedCIDRs,
		IdleTimeoutMin:   cfg.IdleTimeoutMin,
		GraceSec:         cfg.GraceSec,
		MaxPerNode:       cfg.MaxPerNode,
		MaxGlobal:        cfg.MaxGlobal,
	}
}

func (r *WebTermRepo) CreateTerminalSession(rec *webterm.SessionRecord) (*webterm.SessionRecord, error) {
	row := &TerminalSession{
		UserID:   rec.UserID,
		Username: rec.Username,
		NodeUUID: rec.NodeUUID,
		Target:   rec.Target,
		Ref:      rec.Ref,
		ClientIP: rec.ClientIP,
	}
	var (
		created *TerminalSession
		err     error
	)
	if r.audited {
		created, err = r.st.CreateTerminalSessionAudited(r.ctx, r.audit, row, r.object)
	} else {
		created, err = r.st.CreateTerminalSession(row)
	}
	if err != nil {
		return nil, err
	}
	out := *rec
	out.ID = created.ID
	return &out, nil
}

func (r *WebTermRepo) CloseTerminalSession(id uint, bytesIn, bytesOut int64, reason string) error {
	return r.st.CloseTerminalSession(id, bytesIn, bytesOut, reason)
}
