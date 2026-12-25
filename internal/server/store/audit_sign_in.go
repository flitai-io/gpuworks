package store

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// RefusedAccount is why a known account may not sign in, with the account, for
// the audit event of the refusal (ADR 0104 decision 4). It reads as the refusal
// it wraps. The account comes in the error, never as the user of a sign-in, so
// no caller can take it for one that signed in; and whether an account was
// known is for the record only, never for the answer.
type RefusedAccount struct {
	Tenant   TenantID
	ID       uint
	Username string
	refusal  error
}

func refusedAccount(u *User, refusal error) error {
	return &RefusedAccount{Tenant: u.TenantID, ID: u.ID, Username: u.Username, refusal: refusal}
}

func (r *RefusedAccount) Error() string { return r.refusal.Error() }

func (r *RefusedAccount) Unwrap() error { return r.refusal }

// ThrottledAccount is the tenant's account named username, for the event of a
// sign-in that was refused before the account was read; nil when there is none
// or it was not looked up. group is what the caller counts a client by.
//
// The answer of such a refusal must not tell, by its time, whether the name or
// the tenant exists, so the same single read is made for every name, on the
// read pool. It is limited by the client's address and in all, whatever the
// tenant: a limit of its own for each tenant would tell which exist. A sign-in
// over the limit costs no read and is counted as rate_limited. A store that
// keeps no audit events reads nothing.
func (t *TenantStore) ThrottledAccount(ctx context.Context, username, group string) *User {
	if !t.s.KeepsAudit() || t.s.audit.refusals == nil {
		return nil
	}
	if !t.s.audit.refusals.takeToken(RefusalKey{kind: throttledFromAddr, addr: group}, elapsedClock()) {
		t.s.audit.counters.count(AuditDropRateLimited, 1)
		return nil
	}
	u, err := t.UserByUsernameContext(ctx, username)
	if err != nil {
		return nil
	}
	return u
}

// ofSession is a as the owner of the session with hash makes it, in that
// session.
func (a Audit) ofSession(owner *User, hash string) Audit {
	a.Tenant, a.ActorKind = owner.TenantID, AuditActorSession
	a.ActorUserID, a.ActorName, a.CredentialRef = owner.ID, owner.Username, auth.SessionRef(hash)
	return a
}

// sessionOwner is the account of the session with hash, expired or not; nil
// when there is no such session.
func sessionOwner(tx *gorm.DB, hash string) (*User, error) {
	session, err := sessionByHash(tx, hash, time.Time{})
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A session whose account is gone can be ended as well, and is recorded
	// without the name.
	owner := User{ID: session.UserID, TenantID: session.TenantID}
	if err := credentialAccounts(tx, session.TenantID).Limit(1).Find(&owner, session.UserID).Error; err != nil {
		return nil, err
	}
	return &owner, nil
}

// recordAccount records that the write of rec changed the tenant's account id,
// which it has not read. Only a store that keeps audit events reads it.
func (t *TenantStore) recordAccount(tx *gorm.DB, rec *auditTx, id uint) error {
	if !t.s.keepsAudit() {
		return nil
	}
	var u User
	if err := t.users(tx).First(&u, id).Error; err != nil {
		return sessionLookupError(err)
	}
	return rec.ok(UserAuditObject(&u))
}
