package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

// StandbyFenceRecord is the typed JSON payload stored under SettingStandbyFence.
// Ownership: platform.
type StandbyFenceRecord struct {
	Fenced    bool   `json:"fenced"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// WriteFreezeRecord is the typed JSON payload stored under SettingWriteFreeze.
// Ownership: platform.
type WriteFreezeRecord struct {
	Frozen    bool   `json:"frozen"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

func decodeStandbyFence(raw string) (StandbyFenceRecord, error) {
	if isJSONNull(raw) {
		return StandbyFenceRecord{}, errors.New("standby_fence must be a JSON object")
	}
	var rec StandbyFenceRecord
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return StandbyFenceRecord{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return StandbyFenceRecord{}, errors.New("standby_fence has trailing content")
	}
	return rec, nil
}

func decodeWriteFreeze(raw string) (WriteFreezeRecord, error) {
	if isJSONNull(raw) {
		return WriteFreezeRecord{}, errors.New("write_freeze must be a JSON object")
	}
	var rec WriteFreezeRecord
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return WriteFreezeRecord{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return WriteFreezeRecord{}, errors.New("write_freeze has trailing content")
	}
	return rec, nil
}

// SetStandbyFenceOffline persists the standby fencing flag directly on a
// stopped or freshly converted store before the server starts, ensuring active
// background workers never fire a single tick prior to explicit activation.
func (s *Store) SetStandbyFenceOffline(ctx context.Context, fenced bool, reason, by string) error {
	rec := StandbyFenceRecord{
		Fenced:    fenced,
		Reason:    strings.TrimSpace(reason),
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		UpdatedBy: strings.TrimSpace(by),
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.SaveSettingRow(ctx, string(SettingStandbyFence), string(raw))
}
