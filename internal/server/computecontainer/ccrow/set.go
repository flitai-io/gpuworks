package ccrow

import (
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// A set is several compute containers a compiled module makes and runs together
// (ADR 0174): each has a node to itself and is on its network, and all have their
// nodes or none has.

// MaxMembers is how many compute containers a set may have.
const MaxMembers = 256

// Member is a compute container's place in a set.
type Member struct {
	ID     string // of the set, which its module chose
	Module string
	Pos    int // from 0, without gaps
	// Address is its node's address the other members use, "" before it first
	// had a node.
	Address string
	// RDMA gives it the node's RDMA devices.
	RDMA bool
	// Env is the environment its module gives it, below its owner's own.
	Env []Env
}

// Place is the node one member is to have.
type Place struct {
	Pos int
	// Want names the node and all its cards.
	Want      Want
	Candidate Candidate
	Address   string
	RDMA      bool
	Env       []Env
}

// SetClaim asks for the nodes of several members, all or none. With Wait they
// all queue when one cannot be had, each keeping its node's cards from later
// requests.
type SetClaim struct {
	Places []Place
	// MaxMachines is how many nodes the owner's sets may have together, 0 for
	// any number.
	MaxMachines int
	Wait        *time.Time
}

// SetChange is what a request or the platform does to a set.
type SetChange string

// The changes of a set. Each is made to all its members in one transaction.
const (
	SetStop    SetChange = "stop"
	SetRestart SetChange = "restart"
	SetDelete  SetChange = "delete"
	SetKeep    SetChange = "keep"
)

// SetOrder is a SetChange with what it needs: why a set is stopped, or until
// when its idle stop is put off.
type SetOrder struct {
	Change        SetChange
	Code, Message string
	KeepUntil     *time.Time
}

// Replacement gives the member at Place.Pos another node: a new container there
// takes the place of the old one, which is deleted.
type Replacement struct {
	Place Place
	// Volume is the new member's own data volume where the old one's cannot come
	// along, nil otherwise.
	Volume *Volume
	// Env is what the environment of the others becomes, by position.
	Env         map[int][]Env
	MaxMachines int
	MaxVolumes  int
}

// Ready reports whether a member keeps the others from starting no longer: its
// container is there, or everything it is made from is. created and state are its
// own.
func Ready(created bool, state string) bool {
	switch state {
	case proto.ComputeContainerPrepared, proto.ComputeContainerStarting, proto.ComputeContainerRunning:
		return true
	}
	return created
}
