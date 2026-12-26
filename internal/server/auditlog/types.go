package auditlog

// ChainRow is one stored row of a chained audit storage with nullable pointers
// preserved so verifiable NDJSON export distinguishes NULL from empty strings.
type ChainRow struct {
	ID                  uint64
	At                  int64
	TenantID            uint
	ActorKind           string
	ActorUserID         *uint
	ActorName           string
	OnBehalfOf          *string
	Action              string
	ObjectKind          *string
	ObjectID            *string
	ObjectName          *string
	Result              string
	Code                *string
	RetentionDaysBefore *int
	RetentionDaysAfter  *int
	RequestID           *string
	ClientAddr          *string
	PeerAddr            *string
	CredentialRef       *string
	AnchorHash          *string // 64-char hex or nil
	HashVersion         int
	PrevHash            string // 64-char hex
	Hash                string // 64-char hex
}

// RetentionWarning is one product-coded audit retention warning.
type RetentionWarning struct {
	Code    string
	Message string
	Params  map[string]any
}

// RetentionInfo is the current audit retention setting, O(1) usage estimate
// (nil when the storage lacks TrimBySize) and active warnings.
type RetentionInfo struct {
	RetentionDays  int
	MinDays        int
	MaxDays        int
	Rows           *int64
	LimitRows      *int64
	EstimatedBytes *int64
	OldestAt       *int64 // Unix ms UTC; nil when empty
	Warnings       []RetentionWarning
}

// ChainCheck summarizes one bounded page of hash-chain verification.
type ChainCheck struct {
	Checked, TrimmedUnverified int64
	Done                       bool
	Breaks, FailedAnchors      []uint64
	OldestAt, StartAnchorAt    int64
	StartAnchorAction          string
	StartAnchorLeft            int64
	StartID, LastID            uint64
	LastHash                   []byte
}
