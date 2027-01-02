package dto

// StandbyFenceStatus describes whether the control plane is running in fenced
// standby mode (active loops, agent connections, writes and inference blocked
// until explicit activation).
type StandbyFenceStatus struct {
	Fenced    bool   `json:"fenced"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// WriteFreezeStatus describes whether control-plane writes are frozen for
// maintenance or migration while reads and the inference data plane remain live.
type WriteFreezeStatus struct {
	Frozen    bool   `json:"frozen"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// WriteFreezeRequest is the body of PUT /api/v1/maintenance/write-freeze.
type WriteFreezeRequest struct {
	Frozen *bool  `json:"frozen"`
	Reason string `json:"reason,omitempty"`
}
