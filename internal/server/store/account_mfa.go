package store

import (
	"context"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/mfa"
)

// The second factors of a password sign-in (ADR 0143), the part every
// method shares: which factors an account has, checking a code of one,
// removing one, and an administrator's reset of all of them. What a method
// does is in its own file (account_mfa_totp.go), reached through
// mfaMethodStores; every write of mfa_factors and the methods' tables is in
// these files.

var (
	// ErrMFAUnavailable: the store has no secretbox to seal or open a
	// factor's secret with, so it can neither add nor check one.
	ErrMFAUnavailable = errors.New("the server cannot seal a second factor")
	// ErrMFAMethodUnknown: the method is not one of mfa.Methods.
	ErrMFAMethodUnknown = errors.New("unknown second factor method")
	// ErrMFAAlreadyEnrolled: the account already has a factor of the method
	// and the method allows one.
	ErrMFAAlreadyEnrolled = errors.New("the account already has a second factor of this method")
	// ErrMFANotEnrolled: the account has no factor of the method.
	ErrMFANotEnrolled = errors.New("the account has no second factor of this method")
	// ErrMFAEnrollmentInvalid: an enrollment token is not one this server
	// issued to the account for the method, or it expired.
	ErrMFAEnrollmentInvalid = errors.New("the second factor enrollment is invalid or expired")
	// ErrMFACodeInvalid: the code is not a current code of the factor, or
	// it was already accepted once.
	ErrMFACodeInvalid = errors.New("the second factor code is wrong")
	// ErrOwnMFAReset: an administrator removes their own factors with a
	// current code, not by resetting them.
	ErrOwnMFAReset = errors.New("an account removes its own second factor with a current code")
	// ErrLocalAdminMFAReset: a local administrator's factors are reset only
	// offline, by reset-password, like their password.
	ErrLocalAdminMFAReset = errors.New("a local administrator's second factors are not reset by another administrator")
	// ErrMFARequiredByPolicy: the platform security policy requires a primary
	// second factor on this account, so removing the last one is refused.
	ErrMFARequiredByPolicy = errors.New("the platform security policy requires a second factor on this account")
	// ErrMFAMethodNotRemovable: backup recovery codes are managed alongside
	// the primary second factor and cannot be removed directly.
	ErrMFAMethodNotRemovable = errors.New("recovery codes cannot be removed independently")
)

// mfaMethodStore is what the store does for one method: verify checks code
// against factor f inside tx and records what makes it single-use;
// deleteMaterial deletes what the method keeps for the factors ids.
type mfaMethodStore struct {
	verify         func(t *TenantStore, tx *gorm.DB, f *MFAFactor, code string, now time.Time) error
	deleteMaterial func(t *TenantStore, tx *gorm.DB, ids []uint) error
}

// mfaMethodStores has an entry for each of mfa.Methods
// (TestEveryMFAMethodHasAStore).
var mfaMethodStores = map[mfa.Method]mfaMethodStore{
	mfa.MethodTOTP:         {verify: verifyTOTPFactor, deleteMaterial: deleteTOTPMaterial},
	mfa.MethodRecoveryCode: {verify: verifyRecoveryCodeFactor, deleteMaterial: deleteRecoveryCodeMaterial},
}

// MFAMethods returns the methods of the factors of the tenant's account id,
// in the order of mfa.Methods: empty when it has none, so its password
// sign-in needs nothing more.
func (t *TenantStore) MFAMethods(id uint) ([]mfa.Method, error) {
	byUser, err := t.MFAMethodsOfUsers([]uint{id})
	if err != nil {
		return nil, err
	}
	return mfa.Ordered(byUser[id]), nil
}

// MFAFactors returns the factors of the tenant's account id, oldest first.
func (t *TenantStore) MFAFactors(id uint) ([]MFAFactor, error) {
	var rows []MFAFactor
	if err := t.mfaFactors(t.reader()).Where("user_id = ?", id).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// MFAMethodsOfUsers returns the methods of the factors of the tenant's
// accounts ids, in one read, for a page of accounts: an account without a
// factor has no entry.
func (t *TenantStore) MFAMethodsOfUsers(ids []uint) (map[uint][]mfa.Method, error) {
	out := map[uint][]mfa.Method{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []MFAFactor
	if err := t.mfaFactors(t.reader()).Select("user_id", "method").Where("user_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.UserID] = mfa.Ordered(append(out[r.UserID], mfa.Method(r.Method)))
	}
	return out, nil
}

// factorOf reads the account's factor of method in tx: ErrMFANotEnrolled
// when it has none.
func (t *TenantStore) factorOf(tx *gorm.DB, userID uint, method mfa.Method) (*MFAFactor, error) {
	var rows []MFAFactor
	if err := t.mfaFactors(tx).Where("user_id = ? AND method = ?", userID, string(method)).Order("id").Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrMFANotEnrolled
	}
	return &rows[0], nil
}

// VerifyMFA checks code against the account's factor of method, for a
// sign-in or a change that needs the second factor: ErrMFAMethodUnknown,
// ErrMFANotEnrolled, or ErrMFACodeInvalid for a wrong or used code. An
// accepted code cannot be accepted again, and the factor's last use is
// recorded.
func (t *TenantStore) VerifyMFA(userID uint, method mfa.Method, code string, now time.Time) error {
	return t.db().Transaction(func(tx *gorm.DB) error {
		_, err := t.verifyMFATx(tx, userID, method, code, now)
		return err
	})
}

// verifyMFATx is VerifyMFA inside tx; it returns the factor that passed.
func (t *TenantStore) verifyMFATx(tx *gorm.DB, userID uint, method mfa.Method, code string, now time.Time) (*MFAFactor, error) {
	ms, ok := mfaMethodStores[method]
	if !ok || !mfa.Known(method) {
		return nil, ErrMFAMethodUnknown
	}
	f, err := t.factorOf(tx, userID, method)
	if err != nil {
		return nil, err
	}
	if err := ms.verify(t, tx, f, code, now); err != nil {
		return nil, err
	}
	if err := t.mfaFactors(tx).Where("id = ?", f.ID).Update("last_used_at", now.UTC()).Error; err != nil {
		return nil, err
	}
	return f, nil
}

// RemoveMFA removes the account's own factor of method with a current code
// of it (VerifyMFA's errors otherwise). Recovery codes cannot be removed
// independently (ErrMFAMethodNotRemovable); when the last primary factor is
// removed, any recovery codes are removed in the same transaction.
func (t *TenantStore) RemoveMFA(a Audit, userID uint, method mfa.Method, code string, now time.Time) error {
	return t.RemoveMFAWithPolicy(a, userID, method, code, now, false)
}

// RemoveMFAWithPolicy behaves like RemoveMFA, and when privileged is true
// atomically checks SecurityPolicy.RequireMFAForPrivileged inside the write
// transaction before removing the account's last primary factor (returning
// ErrMFARequiredByPolicy without burning the verification code).
func (t *TenantStore) RemoveMFAWithPolicy(a Audit, userID uint, method mfa.Method, code string, now time.Time, privileged bool) error {
	if method == mfa.MethodRecoveryCode {
		return ErrMFAMethodNotRemovable
	}
	return t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		if _, ok := mfaMethodStores[method]; !ok || !mfa.Known(method) {
			return ErrMFAMethodUnknown
		}
		existing, err := t.factorOf(tx, userID, method)
		if err != nil {
			return err
		}
		var backups []MFAFactor
		if mfa.IsPrimary(method) {
			var all []MFAFactor
			if err := t.mfaFactors(tx).Where("user_id = ?", userID).Find(&all).Error; err != nil {
				return err
			}
			otherPrimary := false
			for _, row := range all {
				if row.ID == existing.ID {
					continue
				}
				if mfa.IsPrimary(mfa.Method(row.Method)) {
					otherPrimary = true
				} else if mfa.Method(row.Method) == mfa.MethodRecoveryCode {
					backups = append(backups, row)
				}
			}
			if !otherPrimary {
				if privileged {
					policy, err := readSecurityPolicyTx(tx)
					if err != nil {
						return err
					}
					if policy.RequireMFAForPrivileged {
						return ErrMFARequiredByPolicy
					}
				}
			} else {
				backups = nil
			}
		}
		f, err := t.verifyMFATx(tx, userID, method, code, now)
		if err != nil {
			return err
		}
		toDelete := append([]MFAFactor{*f}, backups...)
		if err := t.deleteFactorsTx(tx, toDelete); err != nil {
			return err
		}
		return t.recordAccount(tx, rec, userID)
	})
}

// ResetUserMFA removes every factor of the tenant's account id for an
// administrator (actor), when its owner lost them: every session of the
// account ends, as when its password is reset, and its next password
// sign-in needs no second factor. An account without one is answered as it
// is. The administrator's own factors are ErrOwnMFAReset and a local
// administrator's ErrLocalAdminMFAReset (ADR 0143 decision 6).
func (t *TenantStore) ResetUserMFA(a Audit, actor, id uint) (*User, error) {
	if id == actor {
		return nil, ErrOwnMFAReset
	}
	var u User
	err := t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		if err := t.users(tx).First(&u, id).Error; err != nil {
			return sessionLookupError(err)
		}
		if u.IsLocalAdmin() {
			return ErrLocalAdminMFAReset
		}
		n, err := t.deleteFactorsOfTx(tx, u.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			rec.unchanged()
			return nil
		}
		if err := t.sessions(tx).Where("user_id = ?", u.ID).Delete(&ManagementSession{}).Error; err != nil {
			return err
		}
		if err := t.endMFAChallengesTx(tx, u.ID); err != nil {
			return err
		}
		rec.afterCommit(func() { t.s.publishManagementSession(strconv.FormatUint(uint64(u.ID), 10), "mfa-reset") })
		return rec.ok(UserAuditObject(&u))
	})
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// deleteFactorsOfTx deletes every factor of the account in tx and answers
// how many there were.
func (t *TenantStore) deleteFactorsOfTx(tx *gorm.DB, userID uint) (int, error) {
	var factors []MFAFactor
	if err := t.mfaFactors(tx).Where("user_id = ?", userID).Find(&factors).Error; err != nil {
		return 0, err
	}
	return len(factors), t.deleteFactorsTx(tx, factors)
}

// deleteFactorsTx deletes factors and what their methods keep for them.
func (t *TenantStore) deleteFactorsTx(tx *gorm.DB, factors []MFAFactor) error {
	if len(factors) == 0 {
		return nil
	}
	byMethod := map[mfa.Method][]uint{}
	ids := make([]uint, 0, len(factors))
	for _, f := range factors {
		byMethod[mfa.Method(f.Method)] = append(byMethod[mfa.Method(f.Method)], f.ID)
		ids = append(ids, f.ID)
	}
	for method, of := range byMethod {
		if ms, ok := mfaMethodStores[method]; ok {
			if err := ms.deleteMaterial(t, tx, of); err != nil {
				return err
			}
		}
	}
	return t.mfaFactors(tx).Where("id IN ?", ids).Delete(&MFAFactor{}).Error
}
