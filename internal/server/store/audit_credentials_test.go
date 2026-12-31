package store

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/priority"
)

// Creating and revoking platform tokens and creating, scoping, prioritizing and
// revoking API keys each leave one event in the object's tenant; repeating the
// same state leaves none.
func TestCredentialWritesRecordTheirEvents(t *testing.T) {
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			in, u, _ := administeredAccount(t, k.s)
			dep := &Deployment{TenantID: u.TenantID, Name: "d", ServedName: "d", Engine: "vllm", State: DeployActive}
			if err := k.s.DB().Create(dep).Error; err != nil {
				t.Fatal(err)
			}
			about := func(e auditlog.Event) AuditObject {
				return AuditObject{kind: e.ObjectKind, id: e.ObjectID, name: e.ObjectName, tenant: TenantID(e.TenantID)}
			}

			a, had := testAudit(), len(k.events())
			a.Mark = &AuditMark{}
			_, tok, err := in.CreatePlatformToken(a, u.ID, "ci-token", PlatformTokenRead, nil)
			if err != nil || !a.Mark.Recorded() {
				t.Fatalf("create token = %v, recorded %v", err, a.Mark.Recorded())
			}
			tokObj := PlatformTokenAuditObject(tok)
			if got := k.events()[had:]; len(got) != 1 || about(got[0]) != tokObj || got[0].TenantID != uint(u.TenantID) {
				t.Errorf("create token left %+v, want %+v", got, tokObj)
			}

			a, had = testAudit(), len(k.events())
			a.Mark = &AuditMark{}
			if _, err := in.DeletePlatformToken(a, u.ID, tok.ID); err != nil || !a.Mark.Recorded() {
				t.Fatalf("delete token = %v, recorded %v", err, a.Mark.Recorded())
			}
			if got := k.events()[had:]; len(got) != 1 || about(got[0]) != tokObj {
				t.Errorf("delete token left %+v, want %+v", got, tokObj)
			}

			a, had = testAudit(), len(k.events())
			a.Mark = &AuditMark{}
			full, err := in.CreateScopedAPIKey(a, "ci-key", u.ID, APIKeyScope{}, &APIKeyPriority{Class: priority.High, Policy: priority.PolicyFixed})
			if err != nil || !a.Mark.Recorded() {
				t.Fatalf("create key = %v, recorded %v", err, a.Mark.Recorded())
			}
			prefix := auth.PrefixOf(full)
			keyObj := AuditObject{kind: auditObjectAPIKey, id: prefix, name: "ci-key", tenant: u.TenantID}
			if got := k.events()[had:]; len(got) != 1 || about(got[0]) != keyObj || got[0].TenantID != uint(u.TenantID) {
				t.Errorf("create key left %+v, want %+v", got, keyObj)
			}
			id, err := k.s.ResolveAPIKey(full)
			if err != nil || id.Priority.Policy != priority.PolicyFixed || id.Priority.ClassID == 0 {
				t.Fatalf("created key priority = %+v, %v", id.Priority, err)
			}

			// Repeating the same scope or priority, or revoking again, leaves no event.
			unchanged := func(what string, do func(Audit) error) {
				t.Helper()
				a, had := testAudit(), len(k.events())
				a.Mark = &AuditMark{}
				if err := do(a); err != nil || !a.Mark.Unchanged() || len(k.events()) != had {
					t.Errorf("%s = %v, unchanged %v, %d events more", what, err, a.Mark.Unchanged(), len(k.events())-had)
				}
			}
			recorded := func(what string, do func(Audit) error) {
				t.Helper()
				a, had := testAudit(), len(k.events())
				a.Mark = &AuditMark{}
				if err := do(a); err != nil || !a.Mark.Recorded() {
					t.Fatalf("%s = %v, recorded %v", what, err, a.Mark.Recorded())
				}
				if got := k.events()[had:]; len(got) != 1 || about(got[0]) != keyObj {
					t.Errorf("%s left %+v, want %+v", what, got, keyObj)
				}
			}

			unchanged("same unrestricted scope", func(a Audit) error { return in.SetAPIKeyScope(a, prefix, APIKeyScope{}) })
			recorded("restrict scope", func(a Audit) error {
				return in.SetAPIKeyScope(a, prefix, APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep.ID}})
			})
			unchanged("same restricted scope", func(a Audit) error {
				return in.SetAPIKeyScope(a, prefix, APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep.ID, dep.ID}})
			})
			unchanged("same priority", func(a Audit) error {
				return in.SetAPIKeyPriority(a, prefix, APIKeyPriority{Class: priority.High, Policy: priority.PolicyFixed})
			})
			recorded("change priority", func(a Audit) error {
				return in.SetAPIKeyPriority(a, prefix, APIKeyPriority{Class: priority.Low, Ceiling: priority.High, Policy: priority.PolicyWithinCeiling})
			})
			unchanged("same default-policy priority", func(a Audit) error {
				return in.SetAPIKeyPriority(a, prefix, APIKeyPriority{Class: priority.Low, Ceiling: priority.High})
			})
			recorded("revoke key", func(a Audit) error { return in.RevokeAPIKey(a, prefix) })
			unchanged("revoke key again", func(a Audit) error { return in.RevokeAPIKey(a, prefix) })
		})
	}
}

// Creating a key with an invalid priority refuses the whole write in one
// transaction: no key exists for a moment, and no audit event is written.
func TestCreateAPIKeyWithInvalidPriorityLeavesNoKeyAndNoEvent(t *testing.T) {
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			in := k.s.InTenant(DefaultTenantID)
			had := len(k.events())
			for _, bad := range []APIKeyPriority{
				{Class: "platinum"},
				{Class: priority.High, Ceiling: priority.Low},
			} {
				a := testAudit()
				a.Mark = &AuditMark{}
				if _, err := in.CreateScopedAPIKey(a, "bad", 0, APIKeyScope{}, &bad); !errors.Is(err, ErrPriorityClassInvalid) || a.Mark.Recorded() || a.Mark.Unchanged() {
					t.Errorf("%+v = %v (mark %+v), want ErrPriorityClassInvalid", bad, err, a.Mark)
				}
			}
			keys, err := in.ListAPIKeys()
			if err != nil {
				t.Fatal(err)
			}
			if len(keys) != 0 || len(k.events()) != had {
				t.Errorf("%d keys and %d events more, want none", len(keys), len(k.events())-had)
			}
		})
	}
}

// Deleting a missing platform token reads on the read pool and never takes the
// writer.
func TestDeletingAMissingPlatformTokenNeverTakesTheWriter(t *testing.T) {
	s := openAuditStore(t, filepath.Join(t.TempDir(), "gpuworks.db"))
	if s.readDB == nil {
		t.Fatal("expected a separate read pool on a file-backed store")
	}
	in := s.InTenant(DefaultTenantID)
	counts := countStatements(t, s)
	clear(counts)
	if _, err := in.DeletePlatformToken(testAudit(), 1, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing delete = %v, want ErrNotFound", err)
	}
	if len(counts) != 0 {
		t.Errorf("missing token delete touched the writer: %v", counts)
	}
}

// A revoked platform token or API key stops authenticating before a blocked
// separate audit storage answers.
func TestARevokedCredentialStopsBeforeTheAuditStorageAnswers(t *testing.T) {
	t.Run("platform token", func(t *testing.T) {
		memory := &auditlogtest.Memory{}
		s := auditStoreOn(t, memory)
		in, u, _ := administeredAccount(t, s)
		full, row, err := in.CreatePlatformToken(testAudit(), u.ID, "tok", PlatformTokenRead, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Prime the verification cache.
		if _, _, err := s.VerifyPlatformToken(full); err != nil {
			t.Fatal(err)
		}
		had := len(memory.Events())
		release := memory.Block(auditlogtest.OpAppend)
		defer release()
		sub := s.Bus.Subscribe(4, "management-session")
		defer sub.Close()
		done := make(chan error, 1)
		go func() {
			_, err := in.DeletePlatformToken(testAudit(), u.ID, row.ID)
			done <- err
		}()
		select {
		case <-sub.C():
		case err := <-done:
			t.Fatalf("returned before the audit storage answered: %v", err)
		case <-time.After(auditAppendLimit):
			t.Fatal("the revocation did not take effect while the append waits")
		}
		if _, _, err := s.VerifyPlatformToken(full); !errors.Is(err, ErrInvalidPlatformToken) {
			t.Errorf("VerifyPlatformToken while blocked = %v, want ErrInvalidPlatformToken", err)
		}
		release()
		if err := <-done; err != nil || len(memory.Events()) != had+1 {
			t.Errorf("delete = %v, %d events more", err, len(memory.Events())-had)
		}
	})

	t.Run("api key", func(t *testing.T) {
		memory := &auditlogtest.Memory{}
		s := auditStoreOn(t, memory)
		in, u, _ := administeredAccount(t, s)
		full, err := in.CreateAPIKey(testAudit(), "k", u.ID)
		if err != nil {
			t.Fatal(err)
		}
		// Prime the verification cache.
		if _, err := s.ResolveAPIKey(full); err != nil {
			t.Fatal(err)
		}
		had := len(memory.Events())
		release := memory.Block(auditlogtest.OpAppend)
		defer release()
		sub := s.Bus.Subscribe(4, "apikey")
		defer sub.Close()
		done := make(chan error, 1)
		go func() {
			done <- in.RevokeAPIKey(testAudit(), auth.PrefixOf(full))
		}()
		select {
		case <-sub.C():
		case err := <-done:
			t.Fatalf("returned before the audit storage answered: %v", err)
		case <-time.After(auditAppendLimit):
			t.Fatal("the revocation did not take effect while the append waits")
		}
		if _, err := s.ResolveAPIKey(full); !errors.Is(err, ErrInvalidAPIKey) {
			t.Errorf("ResolveAPIKey while blocked = %v, want ErrInvalidAPIKey", err)
		}
		release()
		if err := <-done; err != nil || len(memory.Events()) != had+1 {
			t.Errorf("revoke = %v, %d events more", err, len(memory.Events())-had)
		}
	})
}

// After a failed or unknown commit, the credential cache is dropped so this
// process re-reads from the database instead of trusting stale credentials.
func TestCredentialCacheIsDroppedAfterFailedOrUnknownCommit(t *testing.T) {
	for _, kept := range []bool{true, false} {
		t.Run(fmt.Sprintf("committed=%v", kept), func(t *testing.T) {
			s := newAuditStore(t)
			in, u, _ := administeredAccount(t, s)
			dep := &Deployment{TenantID: u.TenantID, Name: "d", ServedName: "d", Engine: "vllm", State: DeployActive}
			if err := s.DB().Create(dep).Error; err != nil {
				t.Fatal(err)
			}

			tokFull, tokRow, err := in.CreatePlatformToken(testAudit(), u.ID, "tok", PlatformTokenRead, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.VerifyPlatformToken(tokFull); err != nil {
				t.Fatal(err)
			}
			failure, repair := failCommits(t, s, kept)
			_, err = in.DeletePlatformToken(testAudit(), u.ID, tokRow.ID)
			repair()
			if !errors.Is(err, failure) {
				t.Fatalf("delete token = %v", err)
			}
			if _, _, err := s.VerifyPlatformToken(tokFull); errors.Is(err, ErrInvalidPlatformToken) != kept {
				t.Errorf("token after commit=%v: %v", kept, err)
			}

			keyFull, err := in.CreateAPIKey(testAudit(), "k1", u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolveAPIKey(keyFull); err != nil {
				t.Fatal(err)
			}
			failure, repair = failCommits(t, s, kept)
			err = in.RevokeAPIKey(testAudit(), auth.PrefixOf(keyFull))
			repair()
			if !errors.Is(err, failure) {
				t.Fatalf("revoke key = %v", err)
			}
			if _, err := s.ResolveAPIKey(keyFull); errors.Is(err, ErrInvalidAPIKey) != kept {
				t.Errorf("key after commit=%v: %v", kept, err)
			}

			scopedFull, err := in.CreateAPIKey(testAudit(), "k2", u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolveAPIKey(scopedFull); err != nil {
				t.Fatal(err)
			}
			failure, repair = failCommits(t, s, kept)
			err = in.SetAPIKeyScope(testAudit(), auth.PrefixOf(scopedFull), APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep.ID}})
			repair()
			if !errors.Is(err, failure) {
				t.Fatalf("set scope = %v", err)
			}
			if id, err := s.ResolveAPIKey(scopedFull); err != nil || id.Restricted != kept {
				t.Errorf("scope after commit=%v: restricted=%v err=%v", kept, id.Restricted, err)
			}

			prioFull, err := in.CreateAPIKey(testAudit(), "k3", u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ResolveAPIKey(prioFull); err != nil {
				t.Fatal(err)
			}
			failure, repair = failCommits(t, s, kept)
			err = in.SetAPIKeyPriority(testAudit(), auth.PrefixOf(prioFull), APIKeyPriority{Class: priority.High, Policy: priority.PolicyFixed})
			repair()
			if !errors.Is(err, failure) {
				t.Fatalf("set priority = %v", err)
			}
			if id, err := s.ResolveAPIKey(prioFull); err != nil || (id.Priority.Policy == priority.PolicyFixed) != kept {
				t.Errorf("priority after commit=%v: policy=%q err=%v", kept, id.Priority.Policy, err)
			}
		})
	}
}

// Without audit events the credential writes add no extra statements; with
// them, one read for the chain head (plus one name read on RevokeAPIKey) and
// one insert into audit_events.
func TestCredentialWritesAddNoStatementWhenOff(t *testing.T) {
	off := newTestStore(t)
	defer off.Close()
	for name, s := range map[string]*Store{"off": off, "on": newAuditStore(t)} {
		in := s.InTenant(DefaultTenantID)
		u, err := in.CreateLocalUser(testAudit(), "ann", "", "gpuworks-test-password-2026")
		if err != nil {
			t.Fatal(err)
		}
		dep := &Deployment{TenantID: DefaultTenantID, Name: "d", ServedName: "d", Engine: "vllm", State: DeployActive}
		if err := s.DB().Create(dep).Error; err != nil {
			t.Fatal(err)
		}
		counts := countStatements(t, s)
		check := func(what string, base map[string]int, extraReads int, do func() error) {
			t.Helper()
			want := maps.Clone(base)
			if s != off {
				want["query"] += 1 + extraReads
				want["create"]++
			}
			clear(counts)
			if err := do(); err != nil {
				t.Fatalf("%s, audit %s: %v", what, name, err)
			}
			got := map[string]int{}
			for _, kind := range []string{"query", "create", "update", "delete"} {
				if counts[kind] > 0 {
					got[kind] = counts[kind]
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("%s, audit %s ran %v, want %v", what, name, got, want)
			}
		}
		var tok *PlatformToken
		check("create token", map[string]int{"create": 1}, 0, func() error {
			var err error
			_, tok, err = in.CreatePlatformToken(testAudit(), u.ID, "t", PlatformTokenRead, nil)
			return err
		})
		check("delete token", map[string]int{"query": 1, "delete": 1}, 0, func() error {
			_, err := in.DeletePlatformToken(testAudit(), u.ID, tok.ID)
			return err
		})
		var prefix string
		// The retirement lookup is part of issuance in both modes.
		check("create key", map[string]int{"create": 1, "query": 1}, 0, func() error {
			full, err := in.CreateAPIKey(testAudit(), "k", u.ID)
			prefix = auth.PrefixOf(full)
			return err
		})
		check("set scope", map[string]int{"query": 2, "update": 1, "delete": 1, "create": 1}, 0, func() error {
			return in.SetAPIKeyScope(testAudit(), prefix, APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep.ID}})
		})
		check("set priority", map[string]int{"query": 2, "update": 1}, 0, func() error {
			return in.SetAPIKeyPriority(testAudit(), prefix, APIKeyPriority{Class: priority.High, Policy: priority.PolicyFixed})
		})
		check("revoke key", map[string]int{"update": 1}, 1, func() error {
			return in.RevokeAPIKey(testAudit(), prefix)
		})
	}
}
