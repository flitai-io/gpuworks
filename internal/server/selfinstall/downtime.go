package selfinstall

import (
	"context"
	"math"
	"strings"
	"time"
)

// StopObservation records when the service stopped so install, upgrade and
// install-history.jsonl can report the true elapsed downtime, including when
// the operator stopped the service beforehand (via `gpuworks stop` or
// `systemctl stop`).
type StopObservation struct {
	At    time.Time
	Prior bool
}

// observeStop returns when the service stopped. When wasActive is true, the
// service is about to be stopped now. When wasActive is false, it inspects
// install-history.jsonl and (under systemd) the unit's InactiveEnterTimestamp
// so prior downtime is not lost.
func (i *Installer) observeStop(ctx context.Context, svc Service, wasActive bool) StopObservation {
	now := i.deps.now().UTC()
	if wasActive {
		return StopObservation{At: now}
	}
	if prior, ok := i.priorStoppedAt(ctx, svc, now); ok {
		return StopObservation{At: prior, Prior: true}
	}
	return StopObservation{At: now}
}

// priorStoppedAt finds the most recent unrecovered stop timestamp for this
// installation from install-history.jsonl and (under systemd) systemd's own
// InactiveEnterTimestamp property.
func (i *Installer) priorStoppedAt(ctx context.Context, svc Service, now time.Time) (time.Time, bool) {
	historyStop, fromFailure := i.historyStoppedAt()
	// A failed stopped-service install or held upgrade leaves the service
	// stopped; preserve its original stop timestamp across retries even if a
	// failed start attempt bumped systemd's InactiveEnterTimestamp later.
	if fromFailure && !historyStop.IsZero() && !historyStop.After(now) {
		return historyStop, true
	}
	var systemdStop time.Time
	if svc.Mode == ModeSystemd {
		if t, ok := i.systemdStoppedAt(ctx, now); ok {
			systemdStop = t
		}
	}
	switch {
	case !systemdStop.IsZero() && (historyStop.IsZero() || systemdStop.After(historyStop.Add(30*time.Second))):
		return systemdStop, true
	case !historyStop.IsZero() && !historyStop.After(now):
		return historyStop, true
	case !systemdStop.IsZero():
		return systemdStop, true
	default:
		return time.Time{}, false
	}
}

// historyStoppedAt inspects install-history.jsonl from newest to oldest
// (ignoring layout-migration entries) for a pending stop: either an explicit
// `gpuworks stop` entry or a failed non-rolled-back install/upgrade that left
// the service stopped.
func (i *Installer) historyStoppedAt() (at time.Time, fromFailure bool) {
	entries, err := ReadHistory(i.layout.HistoryPath())
	if err != nil {
		return time.Time{}, false
	}
	for idx := len(entries) - 1; idx >= 0; idx-- {
		e := entries[idx]
		if e.Action == ActionLayout {
			continue
		}
		switch {
		case e.Action == ActionStop && e.Result == "ok":
			ts := e.StoppedAt
			if ts == "" {
				ts = e.At
			}
			if parsed, ok := parseRFC3339UTC(ts); ok {
				return parsed, false
			}
			return time.Time{}, false
		case (e.Action == ActionInstall || e.Action == ActionUpgrade) && e.Result == "failed" && e.DowntimeSeconds == nil && e.StoppedAt != "":
			if parsed, ok := parseRFC3339UTC(e.StoppedAt); ok {
				return parsed, true
			}
			return time.Time{}, false
		default:
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}

// systemdStoppedAt reads InactiveEnterTimestamp for the service unit in UTC.
// `systemctl show` is a read-only D-Bus query and runs without sudo so sudo's
// default env_reset never strips LC_ALL=C / TZ=UTC. TZ=UTC + LC_ALL=C works on
// every systemd release (including systemd 239 on EL8, which predates
// `systemctl show --timestamp=utc`).
func (i *Installer) systemdStoppedAt(ctx context.Context, now time.Time) (time.Time, bool) {
	out, err := i.deps.Run.Output(ctx, Command{
		Path: "systemctl",
		Args: []string{"show", "-p", "InactiveEnterTimestamp", "--value", ServiceName},
		Env:  []string{"LC_ALL=C", "TZ=UTC"},
	})
	if err != nil {
		return time.Time{}, false
	}
	t, ok := parseSystemdTimestamp(out)
	if !ok || t.After(now) {
		return time.Time{}, false
	}
	return t, true
}

// parseSystemdTimestamp parses a `systemctl show` timestamp string with an
// unambiguous timezone (UTC, RFC3339, or explicit numeric offset). Ambiguous
// zone abbreviations (e.g. CST/PST) are rejected instead of fabricating UTC+0.
func parseSystemdTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "n/a") {
		return time.Time{}, false
	}
	layouts := []string{
		"Mon 2006-01-02 15:04:05 UTC",
		"2006-01-02 15:04:05 UTC",
		time.RFC3339,
		time.RFC3339Nano,
		"Mon 2006-01-02 15:04:05 -0700",
		"Mon 2006-01-02 15:04:05 -07:00",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05 -07:00",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			// Guard against epoch-zero placeholders ("Thu 1970-01-01 00:00:00 UTC").
			if t.Unix() <= 86400 {
				return time.Time{}, false
			}
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func parseRFC3339UTC(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}

func stampOptional(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return stampNow(at)
}

func downtimeDuration(stoppedAt, resumedAt time.Time) time.Duration {
	if stoppedAt.IsZero() {
		return 0
	}
	d := resumedAt.Sub(stoppedAt)
	if d < 0 {
		return 0
	}
	return d
}

// downtimeSecondsPtr returns the measured downtime in seconds rounded to 0.1s
// (nil when stoppedAt is zero). Positive sub-50ms durations round up to 0.1s so
// a real stop is never misreported as zero while zero stays 0 for instant
// synthetic clocks.
func downtimeSecondsPtr(stoppedAt, resumedAt time.Time) *float64 {
	if stoppedAt.IsZero() {
		return nil
	}
	d := downtimeDuration(stoppedAt, resumedAt)
	sec := math.Round(d.Seconds()*10) / 10
	if d > 0 && sec == 0 {
		sec = 0.1
	}
	return &sec
}
