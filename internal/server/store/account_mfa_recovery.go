package store

import (
	"context"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/mfa"
)

// The one-time recovery codes of a password sign-in (ADR 0160): generated
// automatically when a primary second factor (TOTP) is enrolled and replaceable
// via RegenerateRecoveryCodes. Each code is stored only as a SHA-256 hash and
// consumed atomically with a conditional UPDATE so concurrent replays cannot
// both succeed.

// verifyRecoveryCodeFactor checks code against the account's recovery_code
// factor f and marks it used in a single conditional UPDATE.
func verifyRecoveryCodeFactor(t *TenantStore, tx *gorm.DB, f *MFAFactor, code string, now time.Time) error {
	hash := mfa.HashRecoveryCode(code)
	if hash == "" {
		return ErrMFACodeInvalid
	}
	res := t.mfaRecoveryCodes(tx).
		Where("factor_id = ? AND code_hash = ? AND used_at IS NULL", f.ID, hash).
		Update("used_at", now.UTC())
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrMFACodeInvalid
	}
	return nil
}

func deleteRecoveryCodeMaterial(t *TenantStore, tx *gorm.DB, ids []uint) error {
	return t.mfaRecoveryCodes(tx).Where("factor_id IN ?", ids).Delete(&MFARecoveryCode{}).Error
}

// issueRecoveryCodesTx replaces any existing recovery_code factor of userID in
// tx with a fresh factor and mfa.RecoveryCodeCount unused codes, returning the
// plaintext codes once.
func (t *TenantStore) issueRecoveryCodesTx(tx *gorm.DB, userID uint, now time.Time) ([]string, error) {
	codes, err := mfa.NewRecoveryCodes()
	if err != nil {
		return nil, err
	}
	var existing []MFAFactor
	if err := t.mfaFactors(tx).Where("user_id = ? AND method = ?", userID, string(mfa.MethodRecoveryCode)).Find(&existing).Error; err != nil {
		return nil, err
	}
	if err := t.deleteFactorsTx(tx, existing); err != nil {
		return nil, err
	}
	at := now.UTC()
	factor := MFAFactor{TenantID: t.id, UserID: userID, Method: string(mfa.MethodRecoveryCode), CreatedAt: at}
	if err := t.mark(tx).Create(&factor).Error; err != nil {
		return nil, err
	}
	rows := make([]MFARecoveryCode, len(codes))
	for i, c := range codes {
		rows[i] = MFARecoveryCode{
			FactorID: factor.ID,
			TenantID: t.id,
			CodeHash: mfa.HashRecoveryCode(c),
		}
	}
	if err := t.mark(tx).Create(&rows).Error; err != nil {
		return nil, err
	}
	return codes, nil
}

// RegenerateRecoveryCodes replaces the account's recovery codes after
// verifying a current TOTP code in the same audited transaction. Returns the
// newly generated plaintext codes once.
func (t *TenantStore) RegenerateRecoveryCodes(a Audit, userID uint, totpCode string, now time.Time) ([]string, error) {
	var codes []string
	err := t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		if _, err := t.verifyMFATx(tx, userID, mfa.MethodTOTP, totpCode, now); err != nil {
			return err
		}
		var err error
		codes, err = t.issueRecoveryCodesTx(tx, userID, now)
		if err != nil {
			return err
		}
		return t.recordAccount(tx, rec, userID)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// RecoveryCodesRemaining returns how many unused recovery codes the tenant's
// account id currently holds.
func (t *TenantStore) RecoveryCodesRemaining(userID uint) (int, error) {
	return t.recoveryCodesRemainingTx(t.reader(), userID)
}

func (t *TenantStore) recoveryCodesRemainingTx(tx *gorm.DB, userID uint) (int, error) {
	var factorIDs []uint
	if err := t.mfaFactors(tx).Where("user_id = ? AND method = ?", userID, string(mfa.MethodRecoveryCode)).Pluck("id", &factorIDs).Error; err != nil {
		return 0, err
	}
	if len(factorIDs) == 0 {
		return 0, nil
	}
	var count int64
	if err := t.mfaRecoveryCodes(tx).Where("factor_id IN ? AND used_at IS NULL", factorIDs).Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}
