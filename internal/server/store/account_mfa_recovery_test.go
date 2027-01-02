package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/mfa"
)

func TestRecoveryCodesSingleUseRegenerateAndCascadeDelete(t *testing.T) {
	st := openMFAStore(t)
	tenant := st.InTenant(DefaultTenantID)
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)

	e, err := tenant.BeginTOTPEnrollment(1, now)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := tenant.EnableTOTP(SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), 1, e.Token, totpCodeAt(t, e.Secret, now), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != mfa.RecoveryCodeCount {
		t.Fatalf("got %d recovery codes, want %d", len(codes), mfa.RecoveryCodeCount)
	}
	rem, err := tenant.RecoveryCodesRemaining(1)
	if err != nil || rem != mfa.RecoveryCodeCount {
		t.Fatalf("remaining = %d, %v; want %d", rem, err, mfa.RecoveryCodeCount)
	}
	// Plaintext recovery codes must never appear in the DB.
	var stored []MFARecoveryCode
	if err := st.DB().Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range stored {
		for _, c := range codes {
			if strings.Contains(row.CodeHash, c) || strings.Contains(row.CodeHash, mfa.NormalizeRecoveryCode(c)) {
				t.Fatalf("plaintext recovery code leaked in DB row %+v", row)
			}
		}
	}

	// Sign in using recovery_code with lowercase + no dashes; each code works strictly once.
	admin, err := tenant.UserByID(1)
	if err != nil {
		t.Fatal(err)
	}
	ticket, _, methods, err := tenant.BeginMFAChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), admin, now.Add(time.Minute))
	if err != nil || fmt.Sprint(methods) != "[totp recovery_code]" {
		t.Fatalf("begin = %v %v", methods, err)
	}
	formatted := strings.ToLower(strings.ReplaceAll(codes[0], "-", ""))
	u, usedMethod, err := tenant.CompleteMFAChallenge(ticket, mfa.MethodRecoveryCode, formatted, now.Add(time.Minute))
	if err != nil || u.ID != 1 || usedMethod != mfa.MethodRecoveryCode {
		t.Fatalf("complete with recovery code = %v %v %v", u, usedMethod, err)
	}
	if rem, err := tenant.RecoveryCodesRemaining(1); err != nil || rem != mfa.RecoveryCodeCount-1 {
		t.Fatalf("remaining after 1 use = %d, %v", rem, err)
	}

	// Replaying the same recovery code must fail.
	ticket2, _, _, err := tenant.BeginMFAChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), admin, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tenant.CompleteMFAChallenge(ticket2, mfa.MethodRecoveryCode, codes[0], now.Add(2*time.Minute)); !errors.Is(err, ErrMFACodeInvalid) {
		t.Fatalf("replayed recovery code = %v, want ErrMFACodeInvalid", err)
	}

	// Removing recovery_code independently is refused.
	if err := tenant.RemoveMFA(SystemAudit(AuditSourceSeed, auth.AuditMFARemove), 1, mfa.MethodRecoveryCode, codes[1], now.Add(2*time.Minute)); !errors.Is(err, ErrMFAMethodNotRemovable) {
		t.Fatalf("direct remove of recovery_code = %v, want ErrMFAMethodNotRemovable", err)
	}

	// Regenerating recovery codes requires a valid TOTP code and invalidates old codes.
	if _, err := tenant.RegenerateRecoveryCodes(SystemAudit(AuditSourceSeed, auth.AuditMFARecoveryCodesRegenerate), 1, "000000", now.Add(3*time.Minute)); !errors.Is(err, ErrMFACodeInvalid) {
		t.Fatalf("regenerate with wrong TOTP = %v, want ErrMFACodeInvalid", err)
	}
	freshCodes, err := tenant.RegenerateRecoveryCodes(SystemAudit(AuditSourceSeed, auth.AuditMFARecoveryCodesRegenerate), 1, totpCodeAt(t, e.Secret, now.Add(3*time.Minute)), now.Add(3*time.Minute))
	if err != nil || len(freshCodes) != mfa.RecoveryCodeCount {
		t.Fatalf("regenerate = %d, %v", len(freshCodes), err)
	}
	if rem, err := tenant.RecoveryCodesRemaining(1); err != nil || rem != mfa.RecoveryCodeCount {
		t.Fatalf("remaining after regenerate = %d, %v", rem, err)
	}
	// Old unused code no longer works.
	if err := tenant.VerifyMFA(1, mfa.MethodRecoveryCode, codes[1], now.Add(4*time.Minute)); !errors.Is(err, ErrMFACodeInvalid) {
		t.Fatalf("old unused recovery code after regenerate = %v, want ErrMFACodeInvalid", err)
	}
	// Exhaust all fresh codes and verify BeginMFAChallenge omits recovery_code.
	for i, c := range freshCodes {
		if err := tenant.VerifyMFA(1, mfa.MethodRecoveryCode, c, now.Add(time.Duration(5+i)*time.Minute)); err != nil {
			t.Fatalf("fresh code %d failed: %v", i, err)
		}
	}
	_, _, methodsAfterExhaust, err := tenant.BeginMFAChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), admin, now.Add(20*time.Minute))
	if err != nil || fmt.Sprint(methodsAfterExhaust) != "[totp]" {
		t.Fatalf("methods after exhausting recovery codes = %v, %v; want [totp]", methodsAfterExhaust, err)
	}

	// Removing TOTP cascades to remove recovery_code and all its rows.
	if err := tenant.RemoveMFA(SystemAudit(AuditSourceSeed, auth.AuditMFARemove), 1, mfa.MethodTOTP, totpCodeAt(t, e.Secret, now.Add(21*time.Minute)), now.Add(21*time.Minute)); err != nil {
		t.Fatal(err)
	}
	assertNoMFARows(t, st)
}

func TestForcedEnrollmentChallengePurposeSegregationAndCompletion(t *testing.T) {
	st := openMFAStore(t)
	tenant := st.InTenant(DefaultTenantID)
	now := time.Date(2027, 1, 2, 11, 0, 0, 0, time.UTC)
	admin, err := tenant.UserByID(1)
	if err != nil {
		t.Fatal(err)
	}

	enrollTicket, expires, err := tenant.BeginMFAEnrollmentChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), admin, now)
	if err != nil || enrollTicket == "" || !expires.Equal(now.Add(MFAEnrollChallengeTTL)) {
		t.Fatalf("begin enroll challenge = %q %v %v", enrollTicket, expires, err)
	}

	// An enroll ticket must NOT be accepted on the normal verify path.
	if _, err := tenant.MFAChallengeAccount(enrollTicket, now); !errors.Is(err, ErrMFAChallengeInvalid) {
		t.Fatalf("verify lookup accepted enroll ticket: %v", err)
	}
	if _, _, err := tenant.CompleteMFAChallenge(enrollTicket, mfa.MethodTOTP, "123456", now); !errors.Is(err, ErrMFAChallengeInvalid) {
		t.Fatalf("CompleteMFAChallenge accepted enroll ticket: %v", err)
	}
	// Another tenant cannot redeem the enroll ticket.
	if _, _, err := st.InTenant(TenantID(2)).BeginTOTPEnrollmentForChallenge(enrollTicket, now); !errors.Is(err, ErrMFAChallengeInvalid) {
		t.Fatalf("cross-tenant enroll lookup = %v, want ErrMFAChallengeInvalid", err)
	}

	u, enrollment, err := tenant.BeginTOTPEnrollmentForChallenge(enrollTicket, now)
	if err != nil || u.ID != 1 || enrollment.Secret == "" {
		t.Fatalf("BeginTOTPEnrollmentForChallenge = %v %v %v", u, enrollment, err)
	}

	// Wrong codes count against the ticket without enrolling anything.
	for i := 0; i < MFAChallengeAttempts-1; i++ {
		if _, _, _, _, err := tenant.CompleteTOTPEnrollmentAndCreateSession(context.Background(), SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), enrollTicket, enrollment.Token, "000000", now, time.Hour, 24*time.Hour); !errors.Is(err, ErrMFACodeInvalid) {
			t.Fatalf("wrong code %d = %v, want ErrMFACodeInvalid", i, err)
		}
	}
	if got := methodsOf(t, st, 1); got != "[]" {
		t.Fatalf("refused enrollment added %s", got)
	}
	// Valid code on the last allowed attempt enrolls TOTP + recovery codes, creates session, and deletes the ticket atomically.
	enrolledUser, rawCred, session, codes, err := tenant.CompleteTOTPEnrollmentAndCreateSession(context.Background(), SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), enrollTicket, enrollment.Token, totpCodeAt(t, enrollment.Secret, now), now, time.Hour, 24*time.Hour)
	if err != nil || enrolledUser.ID != 1 || rawCred == "" || session == nil || len(codes) != mfa.RecoveryCodeCount {
		t.Fatalf("CompleteTOTPEnrollmentAndCreateSession = %v %q %v %d %v", enrolledUser, rawCred, session, len(codes), err)
	}
	if got := methodsOf(t, st, 1); got != "[totp recovery_code]" {
		t.Fatalf("methods after forced enroll = %s", got)
	}
	// Reusing the enrollment ticket fails.
	if _, _, _, _, err := tenant.CompleteTOTPEnrollmentAndCreateSession(context.Background(), SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), enrollTicket, enrollment.Token, totpCodeAt(t, enrollment.Secret, now.Add(time.Minute)), now.Add(time.Minute), time.Hour, 24*time.Hour); !errors.Is(err, ErrMFAChallengeInvalid) {
		t.Fatalf("reused enroll ticket = %v, want ErrMFAChallengeInvalid", err)
	}

	// A verify ticket must NOT be accepted by BeginTOTPEnrollmentForChallenge.
	verifyTicket, _, _, err := tenant.BeginMFAChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), admin, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tenant.BeginTOTPEnrollmentForChallenge(verifyTicket, now.Add(2*time.Minute)); !errors.Is(err, ErrMFAChallengeInvalid) {
		t.Fatalf("enroll lookup accepted verify ticket: %v", err)
	}
}

func TestRecoveryCodeConcurrentSingleUse(t *testing.T) {
	st := openMFAStore(t)
	tenant := st.InTenant(DefaultTenantID)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	admin, err := tenant.UserByID(1)
	if err != nil {
		t.Fatal(err)
	}
	e, err := tenant.BeginTOTPEnrollment(1, now)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := tenant.EnableTOTP(SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), 1, e.Token, totpCodeAt(t, e.Secret, now), now)
	if err != nil {
		t.Fatal(err)
	}
	const racers = 4
	tickets := make([]string, racers)
	for i := range racers {
		tkt, _, _, err := tenant.BeginMFAChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), admin, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		tickets[i] = tkt
	}
	start := make(chan struct{})
	results := make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, _, err := tenant.CompleteMFAChallenge(tickets[idx], mfa.MethodRecoveryCode, codes[0], now.Add(time.Minute))
			results[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()
	var okCount, invalidCount int
	for _, err := range results {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, ErrMFACodeInvalid):
			invalidCount++
		default:
			t.Errorf("unexpected concurrent error: %v", err)
		}
	}
	if okCount != 1 || invalidCount != racers-1 {
		t.Fatalf("concurrent recovery code outcomes: ok=%d invalid=%d (want 1 and %d)", okCount, invalidCount, racers-1)
	}
	if rem, err := tenant.RecoveryCodesRemaining(1); err != nil || rem != mfa.RecoveryCodeCount-1 {
		t.Fatalf("remaining after concurrent redemption = %d, %v; want %d", rem, err, mfa.RecoveryCodeCount-1)
	}
}

func TestRemoveMFAWithPolicyEnforcesAtomically(t *testing.T) {
	st := openMFAStore(t)
	tenant := st.InTenant(DefaultTenantID)
	now := time.Date(2027, 1, 2, 13, 0, 0, 0, time.UTC)
	e, err := tenant.BeginTOTPEnrollment(1, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.EnableTOTP(SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), 1, e.Token, totpCodeAt(t, e.Secret, now), now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecurityPolicy(SecurityPolicy{RequireMFAForPrivileged: true}); err != nil {
		t.Fatal(err)
	}
	// Privileged removal is refused inside the transaction without burning the TOTP code.
	later := now.Add(time.Minute)
	code := totpCodeAt(t, e.Secret, later)
	if err := tenant.RemoveMFAWithPolicy(SystemAudit(AuditSourceSeed, auth.AuditMFARemove), 1, mfa.MethodTOTP, code, later, true); !errors.Is(err, ErrMFARequiredByPolicy) {
		t.Fatalf("privileged RemoveMFAWithPolicy under policy = %v, want ErrMFARequiredByPolicy", err)
	}
	// Once policy is turned off, the very same code still works (was not burned).
	if err := st.SetSecurityPolicy(SecurityPolicy{RequireMFAForPrivileged: false}); err != nil {
		t.Fatal(err)
	}
	if err := tenant.RemoveMFAWithPolicy(SystemAudit(AuditSourceSeed, auth.AuditMFARemove), 1, mfa.MethodTOTP, code, later, true); err != nil {
		t.Fatalf("RemoveMFAWithPolicy after policy off = %v", err)
	}
	assertNoMFARows(t, st)
}

func TestForcedEnrollmentRefusesDisabledAndLockedAccountsAtomically(t *testing.T) {
	st := openMFAStore(t)
	tenant := st.InTenant(DefaultTenantID)
	now := time.Date(2027, 1, 2, 14, 0, 0, 0, time.UTC)
	u, err := tenant.CreateLocalUser(SystemAudit(AuditSourceSeed, "tests.prepare"), "ops", "", "ops-password-2026")
	if err != nil {
		t.Fatal(err)
	}

	// Disabling or locking an account clears its pending MFA challenges.
	tkt1, _, err := tenant.BeginMFAEnrollmentChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), u, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.LockUser(SystemAudit(AuditSourceSeed, "tests.prepare"), u.ID, LockReasonSecurity, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tenant.BeginTOTPEnrollmentForChallenge(tkt1, now); !errors.Is(err, ErrMFAChallengeInvalid) {
		t.Fatalf("locked account ticket after LockUser = %v, want ErrMFAChallengeInvalid", err)
	}
	if _, err := tenant.UnlockUser(SystemAudit(AuditSourceSeed, "tests.prepare"), u.ID); err != nil {
		t.Fatal(err)
	}

	// Even if a challenge row still exists when the user becomes disabled (race),
	// neither start nor confirm mutates MFA tables.
	tkt2, _, err := tenant.BeginMFAEnrollmentChallenge(SystemAudit(AuditSourceSeed, auth.AuditPasswordAccepted), u, now)
	if err != nil {
		t.Fatal(err)
	}
	_, enrollment, err := tenant.BeginTOTPEnrollmentForChallenge(tkt2, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&User{}).Where("id = ?", u.ID).Update("disabled_at", now).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := tenant.BeginTOTPEnrollmentForChallenge(tkt2, now); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled BeginTOTPEnrollmentForChallenge = %v, want ErrUserDisabled", err)
	}
	if _, _, _, _, err := tenant.CompleteTOTPEnrollmentAndCreateSession(context.Background(), SystemAudit(AuditSourceSeed, auth.AuditMFAEnrollConfirm), tkt2, enrollment.Token, totpCodeAt(t, enrollment.Secret, now), now, time.Hour, 24*time.Hour); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled CompleteTOTPEnrollmentAndCreateSession = %v, want ErrUserDisabled", err)
	}
	if got := methodsOf(t, st, u.ID); got != "[]" {
		t.Fatalf("disabled account mutated MFA factors: %s", got)
	}
	var recCount int64
	if err := st.DB().Model(&MFARecoveryCode{}).Count(&recCount).Error; err != nil || recCount != 0 {
		t.Fatalf("disabled account left %d recovery codes (err=%v)", recCount, err)
	}
}
