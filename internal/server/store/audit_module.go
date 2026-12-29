package store

import (
	"context"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ModuleObject is one object a compiled module's audit event names (ADR 0104
// decision 5). Kind must carry the module's own prefix ("<module>.<type>",
// where <type> is lower_snake), unless Kind, ID and Name are all empty (an
// event without an object). Never put secrets or credentials in ID or Name:
// the core cleans and truncates text, but cannot recognize a secret.
//
// TenantID names the tenant whose audit record receives the event; 0 files it
// in the caller's tenant (or the default tenant without a request). A compiled
// module is trusted and may name any tenant that exists; it answers itself for
// who may cause the event.
type ModuleObject struct {
	Kind, ID, Name string
	TenantID       uint
}

// ModuleEvent is an audit event a compiled module appends outside a main
// database transaction (app.Host.AppendAudit). Action must carry the module's
// own prefix ("<module>.<verb>"). Result is AuditResultOK, AuditResultRefused
// or AuditResultFailed, and Code is required exactly when Result is not ok.
// Never put secrets in Object.ID or Object.Name.
type ModuleEvent struct {
	Action       string
	Object       ModuleObject
	Result, Code string
}

// ModuleAudit is who acts and with which action for ExtensionTables.WriteAudited
// and Store.AppendModuleAudit. Only app.Host (through api.ModuleAudit) builds
// one: a module never states the actor, only the action.
type ModuleAudit struct {
	audit  Audit
	module string
}

// NewModuleAudit binds a to module for WriteAudited and AppendModuleAudit.
func NewModuleAudit(module string, a Audit) ModuleAudit {
	return ModuleAudit{audit: a, module: module}
}

var moduleObjectTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func messagesAuditActionNotOwned(module, action string) error {
	return messages.AuditActionNotOwned(module, action)
}

// checkModuleAction verifies that action belongs to module's "<module>."
// namespace and has a valid audit action form.
func checkModuleAction(module, action string) error {
	if module == "" || !strings.HasPrefix(action, module+".") || !auditlog.ValidAction(action) {
		return messages.AuditActionNotOwned(module, action)
	}
	return nil
}

// checkModuleObject validates mo's kind ownership ("<module>.<type>") and
// verifies that a non-zero mo.TenantID exists in db, whether audit is enabled
// or not.
func checkModuleObject(db *gorm.DB, module string, mo ModuleObject) (AuditObject, error) {
	if mo.Kind != "" || mo.ID != "" || mo.Name != "" {
		suffix, ok := strings.CutPrefix(mo.Kind, module+".")
		if !ok || len(mo.Kind) > auditlog.MaxObjectKind || !moduleObjectTypePattern.MatchString(suffix) {
			return AuditObject{}, messages.AuditObjectKindNotOwned(module, mo.Kind)
		}
	}
	if mo.TenantID != 0 {
		if err := tenantExistsTx(db, TenantID(mo.TenantID)); err != nil {
			return AuditObject{}, err
		}
	}
	if mo.Kind == "" && mo.ID == "" && mo.Name == "" && mo.TenantID == 0 {
		return AuditObject{}, nil
	}
	return AuditObject{
		kind:   mo.Kind,
		id:     mo.ID,
		name:   mo.Name,
		tenant: TenantID(mo.TenantID),
		module: true,
	}, nil
}

// tenantExistsTx checks that a tenant with id exists in db, whether enabled or
// disabled; a missing id is TENANT_NOT_FOUND.
func tenantExistsTx(db *gorm.DB, id TenantID) error {
	var found TenantID
	err := db.Raw(`SELECT id FROM tenants WHERE id = ?`, id).Scan(&found).Error
	if err != nil {
		return err
	}
	if found == 0 {
		return messages.NewProductError(messages.ErrorTenantNotFound, "no tenant has this id", nil)
	}
	return nil
}

// AppendModuleAudit validates e against by.module and appends it once (at most
// auditAppendLimit) via AppendAudit. Action and object-kind ownership and
// named tenant existence are checked whether audit is enabled or not. On a
// request (including public routes), appending raises the request's audit
// mark, and a refused or failed result also sets notOK.
//
// An error returned after validation means the event was lost and counted; the
// module must not undo its own work for it.
func (s *Store) AppendModuleAudit(ctx context.Context, by ModuleAudit, e ModuleEvent) error {
	if err := checkModuleAction(by.module, e.Action); err != nil {
		return err
	}
	obj, err := checkModuleObject(s.reader().WithContext(ctx), by.module, e.Object)
	if err != nil {
		return err
	}
	by.audit.Action = e.Action
	return s.AppendAudit(ctx, by.audit, obj, e.Result, e.Code)
}
