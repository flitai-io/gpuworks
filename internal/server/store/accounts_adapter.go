package store

import (
	"context"
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/server/accounts"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// AccountsStore adapts the server store to accounts.Store, starting in the
// default tenant as a module's Accounts handle does. Every write records an
// extension audit event carrying the module and request origin set by As.
func (s *Store) AccountsStore() accounts.Store {
	return accountStore{all: s, st: s.InTenant(DefaultTenantID)}
}

// accountStore adapts one tenant of the server store to accounts.Store: the
// store's rows become accounts.User and accounts.Account, a missing link on a
// read is accounts.ErrNotLinked, and the store's refusals become the product
// codes a connector reads.
type accountStore struct {
	all    *Store
	st     *TenantStore
	module string
	origin accounts.Origin
}

func (s accountStore) Tenant() uint { return uint(s.st.Tenant()) }

func (s accountStore) In(tenant uint) accounts.Store {
	return accountStore{all: s.all, st: s.all.InTenant(TenantID(tenant)), module: s.module, origin: s.origin}
}

func (s accountStore) As(module string, o accounts.Origin) accounts.Store {
	return accountStore{all: s.all, st: s.st, module: module, origin: o}
}

func (s accountStore) audit(action string) Audit {
	mark, _ := s.origin.Mark.(*AuditMark)
	tenant := s.st.Tenant()
	if tenant == 0 {
		tenant = DefaultTenantID
	}
	return Audit{
		Tenant:     tenant,
		ActorKind:  AuditActorExtension,
		ActorName:  s.module,
		Action:     action,
		RequestID:  s.origin.RequestID,
		ClientAddr: s.origin.ClientAddr,
		PeerAddr:   s.origin.PeerAddr,
		Mark:       mark,
	}
}

// unknownOutcome records a failed event with CLUSTER_WRITE_OUTCOME_UNKNOWN when
// err says a commit may have happened. For a linked account write it names the
// account if readable, otherwise the identity source; never the subject.
func (s accountStore) unknownOutcome(a Audit, source, subject string, lookupAccount bool, err error) {
	if !isUnknownOutcome(err) {
		return
	}
	obj := IdentitySourceAuditObject(source, a.Tenant)
	if lookupAccount {
		if u, _, lookupErr := s.st.LinkedAccount(source, subject); lookupErr == nil {
			obj = UserAuditObject(u)
		}
	}
	s.all.AppendUnknownOutcome(context.Background(), a, obj, err)
}

func isUnknownOutcome(err error) bool {
	var product *messages.ProductError
	return errors.Is(err, ErrStopWriteOutcomeUnknown) ||
		(errors.As(err, &product) && product.Code() == messages.ErrorClusterWriteOutcomeUnknown)
}

func (s accountStore) RecordRefusal(target accounts.User, source, code string) {
	if !s.all.KeepsAudit() {
		return
	}
	a := s.audit(auth.AuditSignIn)
	if target.ID != 0 {
		tenant := s.st.Tenant()
		if tenant == 0 {
			tenant = DefaultTenantID
		}
		a.Tenant = tenant
		u := &User{ID: target.ID, Username: target.Username, TenantID: tenant}
		s.all.RecordRefusal(a, UserAuditObject(u), AuditResultRefused, code, RefusalOfAccount(tenant, u.ID))
		return
	}
	tenant := s.refusalTenant(code)
	a.Tenant = tenant
	group := clientAddrGroup(s.origin.ClientAddr)
	if group == "" {
		group = s.module + ":" + source
	}
	s.all.RecordRefusal(a, IdentitySourceAuditObject(source, tenant), AuditResultRefused, code, RefusalFromAddr(tenant, group))
}

func (s accountStore) refusalTenant(code string) TenantID {
	tenant := s.st.Tenant()
	if code == messages.ErrorTenantNotFound || tenant == 0 || tenant == DefaultTenantID {
		return DefaultTenantID
	}
	if _, err := s.all.TenantByID(context.Background(), tenant); err != nil {
		return DefaultTenantID
	}
	return tenant
}

// accountUser is u as the account rules see it, its state read once at now
// through the store's one decision (ADR 0100 decision 7).
func accountUser(u *User) accounts.User {
	now := time.Now().UTC()
	state := AccountStateOf(u, now)
	out := accounts.User{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Admin: u.IsAdmin(), Disabled: state.State == AccountDisabled}
	if pe, refused := AccountRefusalError(AccountRefusalWithLock(u, AccountUseSignIn, now)); refused {
		out.SignInRefusal = pe
	}
	return out
}

// accountLinkedUser is what a write to a linked account answers: u, or the
// write's refusal, already the product error a connector reads.
func accountLinkedUser(u *User, err error) (accounts.User, error) {
	if err != nil {
		return accounts.User{}, err
	}
	return accountUser(u), nil
}

func (s accountStore) LinkedAccount(source, subject string) (accounts.User, uint, error) {
	u, link, err := s.st.LinkedAccount(source, subject)
	if errors.Is(err, ErrNotFound) {
		return accounts.User{}, 0, accounts.ErrNotLinked
	}
	if err != nil {
		return accounts.User{}, 0, err
	}
	return accountUser(u), link.ID, nil
}

func (s accountStore) CreateExternalUser(username, displayName, source, subject string) (accounts.User, uint, error) {
	a := s.audit(auth.AuditUserCreate)
	u, link, err := s.st.CreateNamedExternalUser(a, username, displayName, source, subject)
	if err != nil {
		s.unknownOutcome(a, source, subject, false, err)
		return accounts.User{}, 0, accountError(err, username)
	}
	return accountUser(u), link.ID, nil
}

func (s accountStore) RenameLinkedAccount(source, subject, username string) (accounts.User, error) {
	a := s.audit(auth.AuditUserRename)
	u, err := s.st.RenameLinkedAccount(a, source, subject, username)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	return accountLinkedUser(u, accountError(err, username))
}

func (s accountStore) SetLinkedAccountDisplayName(source, subject, displayName string) (accounts.User, error) {
	a := s.audit(auth.AuditUserSetDisplayName)
	u, err := s.st.SetLinkedAccountDisplayName(a, source, subject, displayName)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	return accountLinkedUser(u, accountError(err, ""))
}

func (s accountStore) DisableLinkedAccount(source, subject string) (accounts.User, error) {
	a := s.audit(auth.AuditUserDisable)
	u, err := s.st.DisableLinkedAccount(a, source, subject)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	return accountLinkedUser(u, accountError(err, ""))
}

func (s accountStore) EnableLinkedAccount(source, subject string) (accounts.User, error) {
	a := s.audit(auth.AuditUserEnable)
	u, err := s.st.EnableLinkedAccount(a, source, subject)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	return accountLinkedUser(u, accountError(err, ""))
}

func (s accountStore) LockLinkedAccount(source, subject, reason string, until *time.Time) (accounts.User, error) {
	a := s.audit(auth.AuditUserLock)
	u, err := s.st.LockLinkedAccount(a, source, subject, reason, until)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	return accountLinkedUser(u, accountLockError(err, reason, until))
}

func (s accountStore) UnlockLinkedAccount(source, subject string) (accounts.User, error) {
	a := s.audit(auth.AuditUserUnlock)
	u, err := s.st.UnlockLinkedAccount(a, source, subject)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	return accountLinkedUser(u, accountLockError(err, "", nil))
}

// accountLockError is accountError with the codes of a lock: a reason the
// extension may not write, a lock an administrator wrote, an end not after
// now.
func accountLockError(err error, reason string, until *time.Time) error {
	switch {
	case errors.Is(err, ErrAdminLockInForce):
		return messages.WrapProductError(messages.ErrorStateReasonInvalid,
			"an administrator locked this account; an extension cannot change that lock", map[string]any{"reason": LockReasonAdmin}, err)
	case errors.Is(err, ErrStateReasonInvalid):
		return messages.WrapProductError(messages.ErrorStateReasonInvalid,
			"an extension locks with policy or security", map[string]any{"reason": reason}, err)
	case errors.Is(err, ErrLockUntilInvalid):
		return messages.WrapProductError(messages.ErrorAccountLockUntilInvalid,
			"until must be after now", map[string]any{"until": until.UTC().Format(time.RFC3339Nano)}, err)
	}
	return accountError(err, "")
}

func (s accountStore) RevokeLinkedAccountSessions(source, subject string) (accounts.User, int, error) {
	a := s.audit(auth.AuditSignOut)
	u, n, err := s.st.RevokeLinkedAccountSessions(a, source, subject)
	if err != nil {
		s.unknownOutcome(a, source, subject, true, err)
	}
	out, err := accountLinkedUser(u, accountError(err, ""))
	return out, n, err
}

func (s accountStore) AccountsBySource(source string, after uint, limit int) ([]accounts.Account, uint, error) {
	rows, next, err := s.st.AccountsBySource(source, after, limit)
	if err != nil {
		return nil, 0, accountError(err, "")
	}
	out := make([]accounts.Account, len(rows))
	for i, r := range rows {
		out[i] = accounts.Account{Subject: r.Subject, UserID: r.UserID, Username: r.Username, DisplayName: r.DisplayName, Protected: r.Protected, Disabled: r.Disabled}
	}
	return out, next, nil
}

func (s accountStore) IssueSignInTicket(userID, linkID uint, source, handle string, ttl time.Duration) (string, error) {
	return s.st.IssueSignInTicket(userID, linkID, source, handle, ttl)
}

// accountError turns the store's account errors into the product errors a
// connector reads; other errors pass through.
func accountError(err error, username string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrTenantDisabled):
		return messages.TenantDisabled()
	case errors.Is(err, ErrTenantNotFound):
		return messages.WrapProductError(messages.ErrorTenantNotFound, "no tenant has this id", nil, err)
	case errors.Is(err, ErrNotFound):
		return messages.WrapProductError(messages.ErrorExternalIdentityNotFound, "no account is linked to this identity", nil, err)
	case errors.Is(err, ErrProtectedAccount):
		return messages.WrapProductError(messages.ErrorIdentityProtectedUser,
			"an identity connector cannot disable, enable, lock, unlock, rename, set the display name of or sign out an administrator", nil, err)
	case errors.Is(err, ErrUsernameTaken):
		return messages.WrapProductError(messages.ErrorIdentityUsernameTaken, "another account already has this username",
			map[string]any{"username": username}, err)
	case errors.Is(err, ErrIdentityTaken):
		return messages.WrapProductError(messages.ErrorExternalIdentityTaken, "the external identity is already linked", nil, err)
	case errors.Is(err, ErrInvalidIdentity):
		return messages.WrapProductError(messages.ErrorExternalIdentityInvalid, "the source or subject is not a valid external identity", nil, err)
	case errors.Is(err, ErrDisplayNameInvalid):
		return messages.WrapProductError(messages.ErrorExternalIdentityInvalid, "the profile's display name is not a valid display name", nil, err)
	}
	return err
}
