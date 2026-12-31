package ccrow

// NodeCard is a card of a node as placement sees it.
type NodeCard struct {
	Index       int
	Vendor      string
	Model       string
	MemoryBytes int64
	// Free: a claim made now could take it. It is a hint for ranking; the
	// claim checks again.
	Free bool
}

// Node is a node as placement sees it.
type Node struct {
	ID     uint
	UUID   string
	Name   string
	Labels map[string]string
	Online bool
	// Schedulable: no operator keeps new work off it.
	Schedulable bool
	// Batch: a batch system (Slurm) hands out the node's cards, and does not
	// know of the platform's containers.
	Batch       bool
	CPUMillis   int64
	MemoryBytes int64
	// MemoryGiven is what its compute containers have been given of it.
	MemoryGiven int64
	Cards       []NodeCard
}

// NodeName and StorageName are how a node and a storage are shown.
type NodeName struct{ UUID, Name string }

// StorageName also says whether the storage is the same from every node.
type StorageName struct {
	Name   string
	Shared bool
}
