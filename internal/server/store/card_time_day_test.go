package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/rollup"
)

// Run with the tag the store's tests take, as make test does:
//
//	CGO_ENABLED=0 go test -tags tenantguard -run 'TestCardTimeDay|TestRetainUsageKeeps|TestTheCardTimeSnapshot' ./internal/server/store/

// meteredDays has metering begin at midnight of 2026-06-01 and samples a
// minute in the hours of the day and of the next: a deployment's and, on the
// same account, a compute container's.
func meteredDays(t *testing.T) *Store {
	t.Helper()
	st := newTestStore(t)
	anchorMetering(t, st, 0)
	for _, h := range []int{3, 9, 27} {
		at := time.UnixMilli(meteringHour(h) + minuteMS)
		if _, err := st.CommitMeteringMinute(context.Background(), MeteringMinute{Writer: "leader", NowMS: at.UnixMilli(), MinuteMS: at.UnixMilli(), Sampled: true,
			Card: rollup.SampleCardTime(at, time.Minute, []rollup.CardHolding{
				{TenantID: 1, OwnerAccountID: 4, DeploymentID: 17, Cards: []rollup.HeldCard{{Model: "H20", Share: 0.5}}},
				{TenantID: 1, OwnerAccountID: 4, Cards: []rollup.HeldCard{{Model: "H20", Share: 1}, {Model: "H20", Share: 1}}},
				{TenantID: 2, OwnerAccountID: 9, Cards: []rollup.HeldCard{{Model: "H20", Share: 1}}},
			})}); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func closeHours(t *testing.T, st *Store, from, to int) {
	t.Helper()
	for h := from; h < to; h++ {
		if err := st.db.Exec(`INSERT INTO metering_periods (hour_ms, card_samples, closed_at_ms) VALUES (?, 0, 1)
			ON CONFLICT (hour_ms) DO UPDATE SET closed_at_ms = 1`, meteringHour(h)).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func accountTimes(t *testing.T, rows []CardTimeAccount, err error) map[CardTimeAccount]CardTimeCounts {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	out := map[CardTimeAccount]CardTimeCounts{}
	for _, r := range rows {
		counts := r.CardTimeCounts
		r.CardTimeCounts = CardTimeCounts{}
		out[r] = counts
	}
	return out
}

func TestCardTimeDayIsRolledUpOnceEveryHourOfItClosed(t *testing.T) {
	st := meteredDays(t)
	ctx := context.Background()
	closeHours(t, st, 0, 23)
	if err := st.RollupUsageDay(ctx, 20260601, time.UTC); !errors.Is(err, ErrMeteringDayOpen) {
		t.Fatalf("roll-up with the last hour open = %v, want ErrMeteringDayOpen", err)
	}
	if rolled, err := st.UsageDayRolled(ctx, 20260601, time.UTC); err != nil || rolled {
		t.Fatalf("a refused day is rolled: %v, %v", rolled, err)
	}
	closeHours(t, st, 23, 24)
	// The second run replaces what the first wrote.
	for range 2 {
		if err := st.RollupUsageDay(ctx, 20260601, time.UTC); err != nil {
			t.Fatal(err)
		}
	}
	if rolled, err := st.UsageDayRolled(ctx, 20260601, time.UTC); err != nil || !rolled {
		t.Fatalf("the day is not rolled: %v, %v", rolled, err)
	}
	var day UsageRolledDay
	if err := st.db.First(&day, 20260601).Error; err != nil || day.CardSamples == nil || *day.CardSamples != 2 || day.PartialSamples == nil || *day.PartialSamples != 0 {
		t.Fatalf("the day's samples = %+v, %v; want 2 whole ones", day, err)
	}
	days, err := st.CardTimeDayByAccountAcrossTenants(ctx, 20260601, 20260602, 0)
	hours, herr := st.CardTimeByAccountAcrossTenants(ctx, meteringHour(0), meteringHour(24), 0)
	byDay, byHour := accountTimes(t, days, err), accountTimes(t, hours, herr)
	want := map[CardTimeAccount]CardTimeCounts{
		{TenantID: 1, OwnerAccountID: 4}:                          {CardMS: 60_000, WholeCardSeconds: 120, InstanceSeconds: 120},
		{TenantID: 1, OwnerAccountID: 4, ComputeContainers: true}: {CardMS: 240_000, WholeCardSeconds: 240, InstanceSeconds: 120},
		{TenantID: 2, OwnerAccountID: 9, ComputeContainers: true}: {CardMS: 120_000, WholeCardSeconds: 120, InstanceSeconds: 120},
	}
	if len(byDay) != len(want) || len(byHour) != len(want) {
		t.Fatalf("by day %+v, by hour %+v", byDay, byHour)
	}
	for k, w := range want {
		if byDay[k] != w || byHour[k] != w {
			t.Errorf("%+v = %+v by day, %+v by hour, want %+v", k, byDay[k], byHour[k], w)
		}
	}
	one, err := st.CardTimeDayByAccountAcrossTenants(ctx, 20260601, 20260602, 17)
	if err != nil || len(one) != 1 || one[0].ComputeContainers || one[0].CardMS != 60_000 {
		t.Errorf("deployment 17 = %+v, %v", one, err)
	}
}

// A day an earlier release rolled up has no samples and no card time: it is
// rolled up again, but still counts as rolled for the reads of its token
// usage. The day metering began part-way has none and stays as it is.
func TestCardTimeDayOfAnEarlierReleaseIsRolledUpAgain(t *testing.T) {
	st := meteredDays(t)
	ctx := context.Background()
	closeHours(t, st, 0, 24)
	if err := st.db.Create(&UsageRolledDay{Day: 20260601}).Error; err != nil {
		t.Fatal(err)
	}
	if rolled, err := st.UsageDayRolled(ctx, 20260601, time.UTC); err != nil || rolled {
		t.Fatalf("a metering day without its samples is rolled: %v, %v", rolled, err)
	}
	if days, err := st.UsageRolledDays(ctx, 20260601, 20260602); err != nil || !days[20260601] {
		t.Fatalf("its token usage is not rolled: %v, %v", days, err)
	}
	if rolled, err := st.UsageDayRolled(ctx, 20260601, time.FixedZone("west", -5*3600)); err != nil || rolled {
		t.Fatalf("the day that begins after the anchor in its own zone is rolled: %v, %v", rolled, err)
	}
	if rolled, err := st.UsageDayRolled(ctx, 20260601, time.FixedZone("east", 5*3600)); err != nil || !rolled {
		t.Fatalf("the day metering began in is not rolled: %v, %v", rolled, err)
	}
	if err := st.RollupUsageDay(ctx, 20260601, time.UTC); err != nil {
		t.Fatal(err)
	}
	if rolled, err := st.UsageDayRolled(ctx, 20260601, time.UTC); err != nil || !rolled {
		t.Fatalf("after its roll-up it is not rolled: %v, %v", rolled, err)
	}
}

// Retention removes the aged card time and its closed periods, and keeps
// where metering began, the last closed hour and every open one.
func TestRetainUsageKeepsTheAnchorAndTheLastClosedPeriod(t *testing.T) {
	st := meteredDays(t)
	ctx := context.Background()
	closeHours(t, st, 0, 24)
	if err := st.RollupUsageDay(ctx, 20260601, time.UTC); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RetainUsage(ctx, meteringHour(26), 20260601); err != nil {
		t.Fatal(err)
	}
	periods := periodsByHour(t, st)
	_, first := periods[meteringHour(0)]
	_, last := periods[meteringHour(23)]
	_, open := periods[meteringHour(27)]
	if len(periods) != 3 || !first || !last || !open {
		t.Errorf("periods = %v, want the first, the last closed and the open one", periods)
	}
	if rows := cardRows(t, st); len(rows) != 3 || rows[0].HourMS != meteringHour(27) {
		t.Errorf("hours = %+v, want the open hour's", rows)
	}
	var days int64
	if err := acrossTenants(st.db).db.Model(&CardTimeDaily{}).Count(&days).Error; err != nil || days != 3 {
		t.Errorf("%d day rows, %v; want the 3 of a day kept", days, err)
	}
	if _, err := st.RetainUsage(ctx, meteringHour(26), 20260602); err != nil {
		t.Fatal(err)
	}
	if err := acrossTenants(st.db).db.Model(&CardTimeDaily{}).Count(&days).Error; err != nil || days != 0 {
		t.Errorf("%d day rows, %v; want none past the retention", days, err)
	}
}

// A compute container holds its cards whole from the claim to the release,
// under its user; one that waits for cards holds none.
func TestTheCardTimeSnapshotHasTheCardsOfComputeContainers(t *testing.T) {
	f := newWSFixture(t, 3)
	node := f.nodes[0]
	if err := f.s.db.Model(&Node{}).Where("id = ?", node.ID).Update("state", NodeStateOnline).Error; err != nil {
		t.Fatal(err)
	}
	two := f.create(t, f.alice, "two", f.claim(2, node))
	f.create(t, f.bob, "one", f.claim(1, node))
	f.create(t, f.bob, "waits", f.waiting(f.claim(1, node)))
	snap, err := f.s.GPUTimeSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byOwner := map[uint]GPUHolding{}
	for _, h := range snap.Holdings {
		byOwner[h.OwnerAccountID] = h
	}
	a, b := byOwner[f.alice], byOwner[f.bob]
	if len(snap.Holdings) != 2 || len(a.Idents) != 2 || len(b.Idents) != 1 || a.TenantID != DefaultTenantID || a.NodeID != node.ID ||
		a.DeploymentID != 0 || a.VRAMLimitBytes != 0 {
		t.Fatalf("holdings = %+v", snap.Holdings)
	}
	if err := f.s.db.Where("compute_container_id = ?", two.ID).Delete(&CardClaim{}).Error; err != nil {
		t.Fatal(err)
	}
	if snap, err = f.s.GPUTimeSnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, h := range snap.Holdings {
		if h.OwnerAccountID == f.alice {
			t.Errorf("released cards are still held: %+v", h)
		}
	}
}
