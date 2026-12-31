package analytics

import (
	"context"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/rollup"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

func TestAPIKeyRotationKeepsRolledAndHourlyUsageTogether(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	in := f.st.InTenant(store.DefaultTenantID)
	actor := store.SystemAudit(store.AuditSourceSeed, "tests.prepare")
	actor.ActorUserID = 1
	full, err := in.CreateAPIKey(actor, "app", actor.ActorUserID)
	must(err)
	keys, err := in.UserAPIKeys(actor.ActorUserID)
	must(err)
	id := keys[0].ID
	prefix := auth.PrefixOf(full)
	add := func(day, hour int) {
		t.Helper()
		u := rollup.UsageKey{HourMS: f.at(day, hour), APIKeyID: id, UserID: 1, DeploymentID: f.dep, Source: uxrecord.SourceAPI}
		must(f.st.AddUsage(ctx, map[rollup.UsageKey]rollup.Usage{u: {Requests: 1, PromptTokens: 80, CompletionTokens: 20}}))
	}
	check := func(n int, revoked bool) {
		t.Helper()
		page, err := f.svc.Usage(ctx, Query{FromMS: f.at(21, 0), ToMS: f.at(23, 0), Granularity: Day}, UsageFilter{APIKeyID: id})
		must(err)
		if len(page.Rows) != 1 || page.Rows[0].APIKeyID != id || page.Rows[0].APIKeyName != "renamed" || page.Rows[0].APIKeyPrefix != prefix || page.Rows[0].APIKeyRevoked != revoked || int(page.Totals.PromptTokens+page.Totals.CompletionTokens) != n*100 {
			t.Fatalf("usage at %d requests: %+v", n, page.Rows)
		}
		totals, err := f.svc.KeyUsage(ctx, store.DefaultTenantID)
		must(err)
		if len(totals.Items) != 1 || totals.Items[0].APIKeyID != id || totals.Items[0].Prefix != prefix || int(totals.Items[0].Last7Days.Requests) != n || int(totals.Items[0].Today.Requests) != n-1 {
			t.Fatalf("summary at %d requests: %+v", n, totals.Items)
		}
	}
	add(21, 12)
	must(f.st.RollupUsageDay(ctx, 20261021, f.loc))
	must(in.RenameAPIKey(actor, prefix, "renamed"))
	check(1, false)
	for i := range 2 {
		nextID, next, err := in.RotateAPIKey(actor, prefix)
		must(err)
		if nextID != id || auth.PrefixOf(next) == prefix {
			t.Fatal("identity or prefix mismatch")
		}
		prefix = auth.PrefixOf(next)
		add(22, 9+i)
		check(2+i, false)
	}
	must(in.RevokeAPIKey(actor, prefix))
	check(3, true)
	keys, err = in.UserAPIKeys(actor.ActorUserID)
	must(err)
	must(in.EnableAPIKey(actor, prefix, *keys[0].RevokedAt, false))
	check(3, false)
}
