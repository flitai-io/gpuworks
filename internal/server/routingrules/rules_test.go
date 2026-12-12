package routingrules

import (
	"errors"
	"testing"
	"time"
)

func TestDefaultIsSlowStartOnAndSlowReplicaOffAtStandard(t *testing.T) {
	d := Default()
	if !d.SlowStart.Enabled || d.SlowStart.WindowSeconds != 60 || d.SlowStart.InitialConcurrency != 1 {
		t.Fatalf("slow start default = %+v", d.SlowStart)
	}
	if d.SlowReplica.Enabled || d.SlowReplica.Preset != PresetStandard || d.SlowReplica.Threshold != 2 || d.SlowReplica.KeepPercent != 25 {
		t.Fatalf("slow replica default = %+v", d.SlowReplica)
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("default does not validate: %v", err)
	}
}

func TestPresetsResolveToTheirValuesAndCustomToItsOwn(t *testing.T) {
	for _, tc := range []struct {
		rule      SlowReplica
		threshold float64
		keep      int
	}{
		{SlowReplica{Preset: PresetLoose, Threshold: 9, KeepPercent: 9}, 3, 50},
		{SlowReplica{Preset: PresetStandard}, 2, 25},
		{SlowReplica{Preset: PresetStrict}, 1.5, 10},
		{SlowReplica{Preset: PresetCustom, Threshold: 1.7, KeepPercent: 40}, 1.7, 40},
	} {
		threshold, keep := tc.rule.Resolved()
		if threshold != tc.threshold || keep != tc.keep {
			t.Errorf("%s resolves to %v/%d, want %v/%d", tc.rule.Preset, threshold, keep, tc.threshold, tc.keep)
		}
		if n := tc.rule.Normalized(); n.Threshold != tc.threshold || n.KeepPercent != tc.keep {
			t.Errorf("%s normalized = %+v", tc.rule.Preset, n)
		}
	}
}

func TestValidateNamesTheFieldOutOfBounds(t *testing.T) {
	base := Default()
	for _, tc := range []struct {
		name  string
		edit  func(*Rules)
		field string
	}{
		{"window below", func(r *Rules) { r.SlowStart.WindowSeconds = 9 }, "slow_start.window_seconds"},
		{"window above", func(r *Rules) { r.SlowStart.WindowSeconds = 601 }, "slow_start.window_seconds"},
		{"initial zero", func(r *Rules) { r.SlowStart.InitialConcurrency = 0 }, "slow_start.initial_concurrency"},
		{"initial above", func(r *Rules) { r.SlowStart.InitialConcurrency = 65 }, "slow_start.initial_concurrency"},
		{"unknown preset", func(r *Rules) { r.SlowReplica.Preset = "fast" }, "slow_replica.preset"},
		{"custom threshold", func(r *Rules) { r.SlowReplica = SlowReplica{Preset: PresetCustom, Threshold: 1.2, KeepPercent: 50} }, "slow_replica.threshold"},
		{"custom keep", func(r *Rules) { r.SlowReplica = SlowReplica{Preset: PresetCustom, Threshold: 2, KeepPercent: 95} }, "slow_replica.keep_percent"},
	} {
		r := base
		tc.edit(&r)
		var fe *FieldError
		if err := r.Validate(); !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("%s: err = %v, want field %s", tc.name, err, tc.field)
		}
	}
	edge := base
	edge.SlowStart.WindowSeconds, edge.SlowStart.InitialConcurrency = 600, 64
	edge.SlowReplica = SlowReplica{Preset: PresetCustom, Threshold: 1.3, KeepPercent: 5}
	if err := edge.Validate(); err != nil {
		t.Fatalf("bounds themselves rejected: %v", err)
	}
	// A preset's stored values are not the client's: a standard rule with
	// stray numbers is valid and normalized to the preset.
	stray := base
	stray.SlowReplica = SlowReplica{Preset: PresetStandard, Threshold: 99, KeepPercent: 0}
	if err := stray.Validate(); err != nil {
		t.Fatalf("preset with stray values: %v", err)
	}
}

func TestRulesRoundTripAndBrokenStoredValuesAreErrors(t *testing.T) {
	r := Default()
	r.SlowReplica = SlowReplica{Enabled: true, Preset: PresetStrict, Threshold: 99}
	raw, err := EncodeRules(r)
	if err != nil {
		t.Fatal(err)
	}
	if raw != `{"slow_start":{"enabled":true,"window_seconds":60,"initial_concurrency":1},"slow_replica":{"enabled":true,"preset":"strict","threshold":1.5,"keep_percent":10}}` {
		t.Fatalf("stored value = %s", raw)
	}
	back, err := DecodeRules(raw)
	if err != nil || back != r.Normalized() {
		t.Fatalf("decoded %+v %v, want %+v", back, err, r.Normalized())
	}
	if got, err := DecodeRules(""); err != nil || got != Default() {
		t.Fatalf("nothing stored: %+v %v, want the default", got, err)
	}
	for _, raw := range []string{`{`, `{"slow_start":{"window_seconds":5,"initial_concurrency":1},"slow_replica":{"preset":"standard"}}`} {
		if _, err := DecodeRules(raw); err == nil {
			t.Errorf("DecodeRules(%s) accepted a broken value", raw)
		}
	}
	if _, err := EncodeRules(Rules{}); err == nil {
		t.Fatal("EncodeRules accepted zero rules")
	}
}

func TestOverrideResolvesWithSources(t *testing.T) {
	if !(Override{}).IsZero() {
		t.Fatal("an empty override sets a rule")
	}
	o := Override{SlowReplica: &SlowReplica{Enabled: true, Preset: PresetLoose}}
	platform := Default()
	eff := Resolve(platform, o)
	if eff.SlowStartSource != SourcePlatform || eff.SlowStart != platform.SlowStart {
		t.Fatalf("slow start = %+v from %s, want the platform's", eff.SlowStart, eff.SlowStartSource)
	}
	if eff.SlowReplicaSource != SourceDeployment || !eff.SlowReplica.Enabled || eff.SlowReplica.Threshold != 3 || eff.SlowReplica.KeepPercent != 50 {
		t.Fatalf("slow replica = %+v from %s, want the deployment's, normalized", eff.SlowReplica, eff.SlowReplicaSource)
	}
	if err := (Override{SlowStart: &SlowStart{WindowSeconds: 1000, InitialConcurrency: 1}}).Validate(); err == nil {
		t.Fatal("out-of-bounds override accepted")
	}
	if n := o.Normalized(); n.SlowReplica.Threshold != 3 || o.SlowReplica.Threshold != 0 {
		t.Fatal("Normalized must write a copy, not the caller's rule")
	}
}

func TestRampCapRisesLinearlyOverTheWindow(t *testing.T) {
	s := SlowStart{Enabled: true, WindowSeconds: 60, InitialConcurrency: 1}
	for _, tc := range []struct {
		elapsed  time.Duration
		target   int
		cap      int
		limiting bool
	}{
		{0, 32, 1, true},
		{15 * time.Second, 32, 8, true},
		{30 * time.Second, 32, 16, true},
		{59 * time.Second, 32, 31, true},
		{60 * time.Second, 32, 32, false},
		{30 * time.Second, 1, 1, false},
		{-time.Second, 32, 32, false},
	} {
		cap, limiting := s.RampCap(tc.elapsed, tc.target)
		if cap != tc.cap || limiting != tc.limiting {
			t.Errorf("RampCap(%v, %d) = %d %v, want %d %v", tc.elapsed, tc.target, cap, limiting, tc.cap, tc.limiting)
		}
	}
	if cap, limiting := (SlowStart{WindowSeconds: 60, InitialConcurrency: 1}).RampCap(0, 32); limiting || cap != 32 {
		t.Fatalf("disabled slow start limits: %d %v", cap, limiting)
	}
	if got := s.Remaining(37 * time.Second); got != 23*time.Second {
		t.Fatalf("remaining = %v", got)
	}
}

func TestIsSlowComparesAgainstTheResolvedThreshold(t *testing.T) {
	s := SlowReplica{Preset: PresetStandard}
	if !s.IsSlow(960, 430) || s.IsSlow(800, 430) || s.IsSlow(960, 0) {
		t.Fatal("standard preset: 960 vs 430 must be slow, 800 vs 430 and no median not")
	}
	if got := s.KeepFraction(); got != 0.25 {
		t.Fatalf("keep fraction = %v", got)
	}
}

func TestApplicableNeedsSingleNodeReplicasAndNoDisaggregation(t *testing.T) {
	if Applicable(1, 1, false) || !Applicable(2, 1, false) || !Applicable(2, 0, false) || Applicable(4, 1, true) || Applicable(4, 2, false) {
		t.Fatal("routing applies to multi-replica, single-node, non-PD deployments only")
	}
}

func TestControlValidatesAndRoundTripsThroughItsColumns(t *testing.T) {
	for _, tc := range []struct {
		c     Control
		slots int
		field string
	}{
		{Control{Mode: ModeLimit, Limit: 0}, 24, "limit"},
		{Control{Mode: ModeLimit, Limit: 25}, 24, "limit"},
		{Control{Mode: ModeLimit, Limit: 5000}, 0, "limit"},
		{Control{Mode: "stop"}, 24, "mode"},
	} {
		var fe *FieldError
		if err := tc.c.Validate(tc.slots); !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("%+v slots %d: err %v, want field %s", tc.c, tc.slots, err, tc.field)
		}
	}
	for _, c := range []Control{{Mode: ModeNormal}, {Mode: ModePause}, {Mode: ModeLimit, Limit: 8}} {
		if err := c.Validate(24); err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if back := ControlOf(c.Stored()); back != c {
			t.Fatalf("%+v stored and read back as %+v", c, back)
		}
	}
}

func TestCompareUsesTheOtherQualifyingReplicasMedian(t *testing.T) {
	got := Compare([]TTFTSample{{380, 25}, {410, 25}, {450, 25}, {960, 25}, {5000, 3}})
	if !got[3].Compared || got[3].Median != 410 || got[3].Ratio < 2.34 || got[3].Ratio > 2.35 {
		t.Fatalf("slow replica: %+v, want median 410 of the other three", got[3])
	}
	if !got[0].Compared || got[0].Median != 450 {
		t.Fatalf("fast replica: %+v, want median of 410/450/960", got[0])
	}
	if got[4].Compared {
		t.Fatal("a replica with too few samples was compared")
	}
	if alone := Compare([]TTFTSample{{400, 25}, {9000, 2}}); alone[0].Compared {
		t.Fatal("compared with no qualifying sibling")
	}
	if even := Compare([]TTFTSample{{100, 25}, {200, 25}, {300, 25}}); even[0].Median != 250 {
		t.Fatalf("even sibling count median = %v, want 250", even[0].Median)
	}
}
