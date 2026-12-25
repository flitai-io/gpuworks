package extmodule

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// writerModule owns one extension table and exposes routes that write through
// ExtensionTables.WriteAudited and Host.AppendAudit.
type writerModule struct {
	host *app.Host
}

func (*writerModule) Name() string { return "ledger" }

func (*writerModule) Migrations() store.MigrationSet {
	return store.MigrationSet{
		Namespace:   "ledger",
		TablePrefix: "ledger_",
		Migrations: []store.Migration{{
			Version: 1,
			Name:    "init",
			Apply: func(tx *gorm.DB) error {
				return tx.Exec("CREATE TABLE ledger_entries (id TEXT PRIMARY KEY, body TEXT NOT NULL)").Error
			},
		}},
	}
}

func (m *writerModule) Init(_ context.Context, h *app.Host) error {
	m.host = h
	h.MountAPI(m)
	return nil
}

func (m *writerModule) Routes(mt api.Mounter) {
	parseTenant := func(r *http.Request) uint {
		v, _ := strconv.ParseUint(r.URL.Query().Get("tenant_id"), 10, 32)
		return uint(v)
	}
	writeHandler := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		action := q.Get("action")
		if action == "" {
			action = "ledger.write"
		}
		id := q.Get("id")
		kind := q.Get("kind")
		if kind == "" && id != "" {
			kind = "ledger.entry"
		}
		err := m.host.Tables().WriteAudited(r.Context(), m.host.ModuleAudit(r.Context(), action), func(tx *gorm.DB) ([]store.ModuleObject, error) {
			if q.Get("noop") == "1" {
				return nil, nil
			}
			if id != "" {
				if err := tx.Exec("INSERT OR REPLACE INTO ledger_entries (id, body) VALUES (?, ?)", id, "ok").Error; err != nil {
					return nil, err
				}
			}
			return []store.ModuleObject{{Kind: kind, ID: id, Name: q.Get("name"), TenantID: parseTenant(r)}}, nil
		})
		if err != nil {
			status := http.StatusBadRequest
			var pe *messages.ProductError
			if errors.As(err, &pe) && pe.Code() == messages.ErrorTenantNotFound {
				status = http.StatusNotFound
			}
			api.WriteError(w, status, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	appendHandler := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		action := q.Get("action")
		if action == "" {
			action = "ledger.append"
		}
		result := q.Get("result")
		if result == "" {
			result = store.AuditResultOK
		}
		obj := store.ModuleObject{Kind: q.Get("kind"), ID: q.Get("id"), Name: q.Get("name"), TenantID: parseTenant(r)}
		if err := m.host.AppendAudit(r.Context(), store.ModuleEvent{
			Action: action, Object: obj, Result: result, Code: q.Get("code"),
		}); err != nil {
			api.WriteError(w, http.StatusBadRequest, err)
			return
		}
		if status, _ := strconv.Atoi(q.Get("status")); status != 0 {
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(http.StatusOK)
	}

	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/write", Access: api.AccessAdmin, Scope: api.RouteScopeTenant, Action: "ledger.write", Community: true}, http.HandlerFunc(writeHandler))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/append", Access: api.AccessAdmin, Scope: api.RouteScopeTenant, Action: "ledger.append", Community: true}, http.HandlerFunc(appendHandler))
	mt.Handle(api.RouteSpec{Method: http.MethodGet, Pattern: "/x/ledger/export", Access: api.AccessAdmin, Action: "ledger.export", Community: true, AIReadable: true}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := m.host.AppendAudit(r.Context(), store.ModuleEvent{
			Action: "ledger.export", Object: store.ModuleObject{Kind: "ledger.entry", ID: "mcp1", Name: "MCP1"}, Result: store.AuditResultOK,
		}); err != nil {
			api.WriteError(w, http.StatusBadRequest, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/public-write", Access: api.AccessPublic, Action: "ledger.public_write", Community: true}, http.HandlerFunc(writeHandler))
	mt.Handle(api.RouteSpec{Method: http.MethodPost, Pattern: "/x/ledger/public-append", Access: api.AccessPublic, Action: "ledger.public_append", Community: true}, http.HandlerFunc(appendHandler))
}

// On a server without audit enabled, prefix and tenant checks still apply on
// WriteAudited and AppendAudit, valid WriteAudited still writes the module's
// table, and no audit_events table is created.
func TestModuleAuditWritesWithAuditOff(t *testing.T) {
	mod := &writerModule{}
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) {
		cfg.Extensions = app.Extensions{Modules: []app.Module{mod}}
	})
	st := e.Store()

	// Bad action, bad kind, unknown tenant are still refused.
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{Action: "users.create", Result: store.AuditResultOK}); err == nil || !strings.Contains(err.Error(), "ledger") {
		t.Fatalf("bad action with audit off = %v", err)
	}
	var pe *messages.ProductError
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.save", Object: store.ModuleObject{Kind: "other.item", ID: "1"}, Result: store.AuditResultOK,
	}); !errors.As(err, &pe) || pe.Code() != messages.ErrorAuditObjectKindNotOwned {
		t.Fatalf("bad kind with audit off = %v", err)
	}
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.save", Object: store.ModuleObject{Kind: "ledger.entry", ID: "1", TenantID: 999}, Result: store.AuditResultOK,
	}); !errors.As(err, &pe) || pe.Code() != messages.ErrorTenantNotFound {
		t.Fatalf("unknown tenant with audit off = %v", err)
	}

	// Valid WriteAudited writes the table; AppendAudit succeeds; no audit table.
	if err := mod.host.Tables().WriteAudited(context.Background(), mod.host.ModuleAudit(context.Background(), "ledger.save"), func(tx *gorm.DB) ([]store.ModuleObject, error) {
		return []store.ModuleObject{{Kind: "ledger.entry", ID: "off1", Name: "Off1"}},
			tx.Exec("INSERT INTO ledger_entries (id, body) VALUES ('off1', 'ok')").Error
	}); err != nil {
		t.Fatalf("WriteAudited with audit off = %v", err)
	}
	if err := mod.host.AppendAudit(context.Background(), store.ModuleEvent{
		Action: "ledger.ping", Object: store.ModuleObject{Kind: "ledger.entry", ID: "off1", Name: "Off1"}, Result: store.AuditResultOK,
	}); err != nil {
		t.Fatalf("AppendAudit with audit off = %v", err)
	}
	var n int64
	if err := st.DB().Raw("SELECT COUNT(*) FROM ledger_entries WHERE id = 'off1'").Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("ledger_entries count = %d, %v", n, err)
	}
	if st.DB().Migrator().HasTable("audit_events") {
		t.Fatal("audit-off server created audit_events table")
	}
}
