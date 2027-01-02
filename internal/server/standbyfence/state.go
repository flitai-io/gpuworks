// Package standbyfence holds the runtime fencing controller for shadow-cluster
// standby mode and maintenance write-freeze.
//
// Both switches are backed by replicated settings (package replicated) so
// changes made through any member propagate to all members without restarting
// processes. While fenced in standby mode, active control loops are held
// fail-closed by default and only cluster-infrastructure loops run.
package standbyfence

import (
	"encoding/json"
	"errors"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/replicated"
)

var (
	standbyFencedNotice = messages.NewProductError(
		messages.ErrorClusterStandbyFenced,
		"this shadow cluster is in fenced standby mode; reads and standby activation work, while active control loops, agent connections, writes and inference are refused until activated",
		nil,
	)
	writeFrozenNotice = messages.NewProductError(
		messages.ErrorMaintenanceWriteFrozen,
		"control-plane writes are frozen for maintenance; reads and inference remain available until unfrozen",
		nil,
	)
)

// StandbyFencedError returns the canonical product error for a fenced standby cluster.
func StandbyFencedError() *messages.ProductError { return standbyFencedNotice }

// WriteFrozenError returns the canonical product error for a write-frozen control plane.
func WriteFrozenError() *messages.ProductError { return writeFrozenNotice }

var standbyCodec = replicated.Codec[dto.StandbyFenceStatus]{
	Decode: func(raw string) (dto.StandbyFenceStatus, error) {
		if strings.TrimSpace(raw) == "null" {
			return dto.StandbyFenceStatus{}, errors.New("standby_fence must be a JSON object")
		}
		var out dto.StandbyFenceStatus
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return dto.StandbyFenceStatus{}, err
		}
		return out, nil
	},
	Encode: func(v dto.StandbyFenceStatus) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}

var freezeCodec = replicated.Codec[dto.WriteFreezeStatus]{
	Decode: func(raw string) (dto.WriteFreezeStatus, error) {
		if strings.TrimSpace(raw) == "null" {
			return dto.WriteFreezeStatus{}, errors.New("write_freeze must be a JSON object")
		}
		var out dto.WriteFreezeStatus
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return dto.WriteFreezeStatus{}, err
		}
		return out, nil
	},
	Encode: func(v dto.WriteFreezeStatus) (string, error) {
		b, err := json.Marshal(v)
		return string(b), err
	},
}
