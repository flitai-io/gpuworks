// Package taskrow holds the shapes the store answers the task center's
// reads in (ADR 0149): a window over one owner's rows, and the plain rows
// of the owners whose rules live beside the store rather than in a service
// package of their own (benchmark runs, model file operations, image
// transfers, network tests, inference instances on a node). It is a leaf:
// the store and package tasks both import it, and it imports nothing.
package taskrow

import "time"

// BoundMode says how a Window's cursor cuts an owner's rows, ordered newest
// first by their time and then by their own ID, descending.
type BoundMode int

const (
	// BoundNone: the first page, no cursor.
	BoundNone BoundMode = iota
	// BoundBefore: rows strictly older than At.
	BoundBefore
	// BoundAtOrBefore: rows not newer than At.
	BoundAtOrBefore
	// BoundTuple: rows older than At, or as old with an ID below ID.
	BoundTuple
)

// Window is one page's read of one owner's rows: the rows in progress (any
// age) and the rows that ended at or after Since, newest first, cut by the
// cursor, at most Limit of them.
type Window struct {
	// ActiveStates are the owner's states of rows in progress to read, at
	// any age; EndedStates those of ended rows to read, ended (or, for an
	// owner without an end time, last changed) at or after Since. Either
	// empty skips that half: a phase filter may ask for one only.
	ActiveStates []string
	EndedStates  []string
	Since        time.Time
	Mode         BoundMode
	At           time.Time
	ID           string
	// NodeID narrows to rows on that node; 0 keeps every node.
	NodeID uint
	// UserID narrows to one user's rows where the owner has users; 0 keeps
	// every user's.
	UserID uint
	// Text narrows to rows whose name contains it.
	Text string
	// Group narrows to one run group (owners with groups only).
	Group string
	Limit int
}

// Benchmark is one benchmark run (evaluation run).
type Benchmark struct {
	ID           uint
	Name         string
	State        string
	DeploymentID uint
	Deployment   string
	Model        string
	// LoadOrigin is the node UUID that sends the load, or "server".
	LoadOrigin string
	Error      string
	// Progress is the latest report (proto.BenchmarkStatus as JSON) of a
	// run in progress or failed, "" for the others.
	Progress  string
	CreatedAt time.Time
	StartedAt *time.Time
	EndedAt   *time.Time
}

// ModelFileOp is a model file row while it downloads, syncs or copies, or
// after such an operation failed.
type ModelFileOp struct {
	ID          uint
	ModelID     uint
	Model       string
	NodeID      uint
	StorageID   uint
	State       string
	Acquisition string
	Code        string
	Message     string
	SizeBytes   int64
	DoneBytes   int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ImageTransfer is an image version's row on a node while it is pulled or
// synced, or after that failed.
type ImageTransfer struct {
	ID             uint
	ImageVersionID uint
	SeriesID       uint
	Ref            string
	NodeID         uint
	State          string
	Source         string
	Code           string
	Message        string
	SizeBytes      int64
	DoneBytes      int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// NetworkTest is one network test run, without its pairs.
type NetworkTest struct {
	ID          uint
	NetworkID   uint
	Network     string
	Status      string
	Kind        string
	PairCount   int
	PassedCount int
	StartedAt   time.Time
	FinishedAt  *time.Time
}

// Inference is an inference instance placed on a node, with its cards.
type Inference struct {
	UUID         string
	Name         string
	DeploymentID uint
	Deployment   string
	State        string
	GPUIndexes   []int
	Port         int
	StartedAt    *time.Time
}

// NodeRef is a node's UUID and name.
type NodeRef struct {
	UUID string
	Name string
}
