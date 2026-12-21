package proto

const (
	ErrorVFPoolUnsupported = "VF_POOL_UNSUPPORTED"
	ErrorVFPoolInvalid     = "VF_POOL_INVALID"
	ErrorVFPoolBusy        = "VF_POOL_BUSY"
	ErrorVFPoolUnverified  = "VF_POOL_UNVERIFIED"

	CapVFPool     = "card.vf_pool"
	RPCNodeVFPool = "node.vf_pool"
)

// VFPoolChange names the physical card, never the current CLI ordinal.
// Both counts are required: omitting a target must never destroy a pool.
type VFPoolChange struct {
	UUID string `json:"uuid"`
	BDF  string `json:"pcie_bdf"`
	From *int   `json:"from_count"`
	To   *int   `json:"count"`
}

func (req VFPoolChange) Valid() bool {
	if req.UUID == "" || req.BDF == "" || req.From == nil || req.To == nil {
		return false
	}
	from, to := *req.From, *req.To
	return from == 0 && (to == 2 || to == 4) || (from == 2 || from == 4) && to == 0
}

type VFPoolResult struct {
	Verified bool `json:"verified"`
}
