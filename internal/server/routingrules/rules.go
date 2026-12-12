// Package routingrules defines the gateway routing rules a platform
// administrator sets for multi-replica deployments: slow start (a replica
// that has just become ready gets few concurrent requests at first) and slow
// replica handling (a replica answering much slower than its siblings gets a
// smaller share). It is the one place their fields, defaults, presets, bounds
// and the resolution of a deployment's effective rules are defined: the store
// keeps them as text, the gateway applies them, the API serves and validates
// them, and the console shows what the API hands it.
//
// The package is a leaf: it imports nothing from this repository.
package routingrules

import (
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// SlowStart ramps a newly serving replica's concurrent requests from
// InitialConcurrency up to its run slots over WindowSeconds.
type SlowStart struct {
	Enabled            bool `json:"enabled"`
	WindowSeconds      int  `json:"window_seconds"`
	InitialConcurrency int  `json:"initial_concurrency"`
}

// Preset names a slow replica sensitivity: the threshold and the share kept
// are the preset's, or the rule's own for PresetCustom.
type Preset string

const (
	PresetLoose    Preset = "loose"
	PresetStandard Preset = "standard"
	PresetStrict   Preset = "strict"
	PresetCustom   Preset = "custom"
)

// SlowReplica gives a replica whose time to first token is Threshold times
// the median of its siblings' or more only KeepPercent of the requests it
// would otherwise get.
type SlowReplica struct {
	Enabled     bool    `json:"enabled"`
	Preset      Preset  `json:"preset"`
	Threshold   float64 `json:"threshold"`
	KeepPercent int     `json:"keep_percent"`
}

// Rules are the platform's default routing rules (one settings row).
type Rules struct {
	SlowStart   SlowStart   `json:"slow_start"`
	SlowReplica SlowReplica `json:"slow_replica"`
}

// Override is what one deployment sets for itself: a rule it leaves nil
// follows the platform's.
type Override struct {
	SlowStart   *SlowStart   `json:"slow_start,omitempty"`
	SlowReplica *SlowReplica `json:"slow_replica,omitempty"`
}

// Source says where an effective rule comes from.
type Source string

const (
	SourcePlatform   Source = "platform"
	SourceDeployment Source = "deployment"
)

// Effective are a deployment's rules in force, and where each comes from.
type Effective struct {
	Rules
	SlowStartSource   Source `json:"slow_start_source"`
	SlowReplicaSource Source `json:"slow_replica_source"`
}

// Bounds of every numeric value. The console reads them from the API
// (Dictionary) rather than knowing them.
const (
	WindowSecondsMin      = 10
	WindowSecondsMax      = 600
	WindowSecondsDefault  = 60
	InitialConcurrencyMin = 1
	InitialConcurrencyMax = 64
	ThresholdMin          = 1.3
	ThresholdMax          = 5
	KeepPercentMin        = 5
	KeepPercentMax        = 90
)

// SlowReplicaRecovery is how long a slow replica must stay under its
// threshold before it gets its full share again.
const SlowReplicaRecovery = time.Minute

// presetValues are each preset's threshold and kept share.
var presetValues = map[Preset]struct {
	threshold float64
	keep      int
}{
	PresetLoose:    {3, 50},
	PresetStandard: {2, 25},
	PresetStrict:   {1.5, 10},
}

// Default is what an installation starts with: slow start on for a minute
// from one request; slow replica handling off at the standard sensitivity.
func Default() Rules {
	threshold, keep := PresetStandard.values()
	return Rules{
		SlowStart:   SlowStart{Enabled: true, WindowSeconds: WindowSecondsDefault, InitialConcurrency: 1},
		SlowReplica: SlowReplica{Enabled: false, Preset: PresetStandard, Threshold: threshold, KeepPercent: keep},
	}
}

func (p Preset) values() (float64, int) {
	v := presetValues[p]
	return v.threshold, v.keep
}

// Resolved is the threshold and kept share the rule applies: its preset's,
// or its own when custom.
func (s SlowReplica) Resolved() (threshold float64, keepPercent int) {
	if s.Preset == PresetCustom {
		return s.Threshold, s.KeepPercent
	}
	return s.Preset.values()
}

// Normalized is s with a preset's values written into Threshold and
// KeepPercent, so what is stored and shown says what applies.
func (s SlowReplica) Normalized() SlowReplica {
	s.Threshold, s.KeepPercent = s.Resolved()
	return s
}

// FieldError names a value out of its bounds, by JSON path, with the bounds.
type FieldError struct {
	Field string
	Min   float64
	Max   float64
	// Values lists the accepted values of a field that takes one of a set.
	Values []string
}

func (e *FieldError) Error() string {
	if len(e.Values) > 0 {
		return fmt.Sprintf("%s must be one of %v", e.Field, e.Values)
	}
	return fmt.Sprintf("%s must be between %v and %v", e.Field, e.Min, e.Max)
}

// Validate reports the first value out of its bounds. A disabled rule's
// values are checked too: they are what turning it on applies.
func (s SlowStart) Validate(prefix string) error {
	if s.WindowSeconds < WindowSecondsMin || s.WindowSeconds > WindowSecondsMax {
		return &FieldError{Field: prefix + "window_seconds", Min: WindowSecondsMin, Max: WindowSecondsMax}
	}
	if s.InitialConcurrency < InitialConcurrencyMin || s.InitialConcurrency > InitialConcurrencyMax {
		return &FieldError{Field: prefix + "initial_concurrency", Min: InitialConcurrencyMin, Max: InitialConcurrencyMax}
	}
	return nil
}

// Validate reports the first value out of its bounds; a preset's own
// values are not the client's to send, so only a custom rule's are checked.
func (s SlowReplica) Validate(prefix string) error {
	if _, ok := presetValues[s.Preset]; !ok && s.Preset != PresetCustom {
		return &FieldError{Field: prefix + "preset", Values: []string{string(PresetLoose), string(PresetStandard), string(PresetStrict), string(PresetCustom)}}
	}
	if s.Preset != PresetCustom {
		return nil
	}
	if math.IsNaN(s.Threshold) || s.Threshold < ThresholdMin || s.Threshold > ThresholdMax {
		return &FieldError{Field: prefix + "threshold", Min: ThresholdMin, Max: ThresholdMax}
	}
	if s.KeepPercent < KeepPercentMin || s.KeepPercent > KeepPercentMax {
		return &FieldError{Field: prefix + "keep_percent", Min: KeepPercentMin, Max: KeepPercentMax}
	}
	return nil
}

// Validate reports the first value of r out of its bounds.
func (r Rules) Validate() error {
	if err := r.SlowStart.Validate("slow_start."); err != nil {
		return err
	}
	return r.SlowReplica.Validate("slow_replica.")
}

// Validate reports the first value o sets out of its bounds.
func (o Override) Validate() error {
	if o.SlowStart != nil {
		if err := o.SlowStart.Validate("slow_start."); err != nil {
			return err
		}
	}
	if o.SlowReplica != nil {
		return o.SlowReplica.Validate("slow_replica.")
	}
	return nil
}

// IsZero reports whether o follows the platform for every rule.
func (o Override) IsZero() bool { return o.SlowStart == nil && o.SlowReplica == nil }

// Normalized is r with each preset's values written out.
func (r Rules) Normalized() Rules {
	r.SlowReplica = r.SlowReplica.Normalized()
	return r
}

// Normalized is o with a preset's values written out.
func (o Override) Normalized() Override {
	if o.SlowReplica != nil {
		s := o.SlowReplica.Normalized()
		o.SlowReplica = &s
	}
	return o
}

// Resolve is a deployment's effective rules: each one it overrides is its
// own, the rest are the platform's.
func Resolve(platform Rules, o Override) Effective {
	out := Effective{Rules: platform.Normalized(), SlowStartSource: SourcePlatform, SlowReplicaSource: SourcePlatform}
	if o.SlowStart != nil {
		out.SlowStart, out.SlowStartSource = *o.SlowStart, SourceDeployment
	}
	if o.SlowReplica != nil {
		out.SlowReplica, out.SlowReplicaSource = o.SlowReplica.Normalized(), SourceDeployment
	}
	return out
}

// DecodeRules reads the stored platform rules: Default when nothing is
// stored. A stored value that does not read or is out of bounds is an error,
// for the caller to report; it never silently becomes the defaults.
func DecodeRules(raw string) (Rules, error) {
	if raw == "" {
		return Default(), nil
	}
	var r Rules
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return Default(), fmt.Errorf("decode routing rules: %w", err)
	}
	if err := r.Validate(); err != nil {
		return Default(), fmt.Errorf("stored routing rules: %w", err)
	}
	return r.Normalized(), nil
}

// EncodeRules validates r and returns its stored value.
func EncodeRules(r Rules) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(r.Normalized())
	return string(b), err
}
