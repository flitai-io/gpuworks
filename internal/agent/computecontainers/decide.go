package computecontainers

import "gpuworks.ai/gpuworks/internal/proto"

// What a step does next is decided here, apart from doing it: from the body,
// what the marker records and what the runtime answered.

type action int

const (
	// For a container that exists.
	actRecreate      action = iota + 1 // its generation is over: remove it and the writable layer
	actStop                            // it runs and is to be stopped
	actReportStopped                   // nothing to do but say so
	actRebind                          // it was made with other cards
	actRestart                         // a new start of one that still runs
	actWatch                           // it runs as it should
	actEnded                           // it ran and ended by itself
	actStart                           // start it again
	// For a compute container without a container.
	actCreateFromRebind // the files are in a binding image
	actLost             // it existed and is gone
	actCreate           // never made: pull and create
)

// observed is what a step saw of an existing container.
type observed struct {
	running bool
	// ran: it ran under this worker since its last start.
	ran bool
	// restart: a new start came while it may still run from the one before.
	restart    bool
	generation int64
	binding    int64
}

func decideExisting(spec proto.ComputeContainer, o observed) action {
	switch {
	case o.generation < spec.Generation:
		return actRecreate
	case spec.Desired == proto.ComputeContainerDesiredStopped && o.running:
		return actStop
	case spec.Desired == proto.ComputeContainerDesiredStopped:
		return actReportStopped
	case o.binding != spec.Binding:
		return actRebind
	case o.running && o.restart:
		return actRestart
	case o.running:
		return actWatch
	case o.ran:
		// Never started again behind the user's back.
		return actEnded
	}
	return actStart
}

func decideAbsent(spec proto.ComputeContainer, mk marker) action {
	stopped := spec.Desired == proto.ComputeContainerDesiredStopped
	switch {
	case mk.RebindImage != "" && mk.Generation == spec.Generation:
		// A rebind removed the old container and did not make the new one.
		if stopped {
			return actReportStopped
		}
		return actCreateFromRebind
	case spec.Created || (mk.Created && mk.Generation >= spec.Generation):
		return actLost
	case stopped:
		return actReportStopped
	}
	return actCreate
}

// snapshotDue is whether the body asks for a snapshot newer than the last one
// taken.
func snapshotDue(spec proto.ComputeContainer, last ...*proto.ComputeContainerSnapshotStatus) bool {
	if spec.Snapshot == nil {
		return false
	}
	for _, s := range last {
		if s != nil && spec.Snapshot.Seq <= s.Seq {
			return false
		}
	}
	return true
}
