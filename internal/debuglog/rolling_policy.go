package debuglog

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

type rollingPolicy struct {
	Enabled   bool          `json:"enabled"`
	Retention time.Duration `json:"retention_ns"`
	MaxBytes  int64         `json:"max_bytes"`
}

func (p rollingPolicy) validate() error {
	if p.Retention < time.Minute || p.Retention > MaxRetention || p.MaxBytes < 1 || p.MaxBytes > MaxServerMiB<<20 {
		return errors.New("invalid rolling DEBUG retention or capacity")
	}
	return nil
}

func (r *Rolling) loadPolicy() error {
	b, err := os.ReadFile(filepath.Join(r.dir, "policy.json"))
	if os.IsNotExist(err) {
		r.policyDirty = true
		return nil
	}
	if err != nil {
		return err
	}
	var p rollingPolicy
	if err = json.Unmarshal(b, &p); err == nil {
		err = p.validate()
	}
	if err != nil {
		slog.Warn("ignoring invalid local rolling DEBUG policy until the server restores it", "dir", r.dir, "err", err)
		r.enabled.Store(false)
		r.policyDirty = true
		return nil
	}
	r.enabled.Store(p.Enabled)
	r.maxBytes = p.MaxBytes
	r.retention = p.Retention
	return nil
}

// Configure takes effect for existing files as well as subsequent writes.
func (r *Rolling) Configure(enabled bool, retention time.Duration, maxBytes int64) error {
	p := rollingPolicy{enabled, retention, maxBytes}
	if err := p.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return os.ErrClosed
	}
	if !r.policyDirty && r.enabled.Load() == enabled && r.retention == retention && r.maxBytes == maxBytes {
		return r.pruneLocked(r.now(), 0)
	}
	r.policyDirty = true
	if !enabled {
		r.enabled.Store(false)
	}
	// A full volume may have no space for policy.json.new. Apply only
	// restrictions before persisting, never an enable or a larger budget.
	if retention < r.retention || maxBytes < r.maxBytes {
		r.retention = min(r.retention, retention)
		r.maxBytes = min(r.maxBytes, maxBytes)
		r.signal()
		if err := r.pruneLocked(r.now(), 0); err != nil {
			return err
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	path := filepath.Join(r.dir, "policy.json")
	if err := os.WriteFile(path+".new", b, 0600); err != nil {
		return err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return err
	}
	r.policyDirty = false
	r.retention = retention
	r.maxBytes = maxBytes
	r.enabled.Store(enabled)
	r.signal()
	return r.pruneLocked(r.now(), 0)
}
