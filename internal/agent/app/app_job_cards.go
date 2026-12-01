package app

import (
	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// The cards an app's job runs hold are the platform's, as an instance's
// are: package apps owns the runs and says which cards they hold
// (apps.Manager.JobCards); the card occupancy asks it beside the engine
// (cardsInUse), so a job's process is never reported as somebody else's
// and the runtime check never runs on a card a job uses. The composition
// root hands the reader over; NodeRuntime holds no field for it.

// jobCardsReader returns the cards job runs hold: identities, and device
// indexes for runs whose cards came without one.
type jobCardsReader func() (idents []string, indexes []int)

func (o *cardOccupancy) setJobCards(read jobCardsReader) {
	if read == nil {
		o.jobCards.Store(nil)
		return
	}
	o.jobCards.Store(&read)
}

// heldByJobs is what the job runs hold now; nothing when the node runs none.
func (o *cardOccupancy) heldByJobs() ([]string, []int) {
	read := o.jobCards.Load()
	if read == nil {
		return nil, nil
	}
	return (*read)()
}

// appJobCards is the manager's reader, nil for a node without apps.
func appJobCards(m *apps.Manager) jobCardsReader {
	if m == nil {
		return nil
	}
	return m.JobCards
}

// engineDeviceGrants is how a job run's container is given its cards: the
// engine's device injection, the one an instance's container goes through.
// Nil without an engine: the node then runs no job runs.
func engineDeviceGrants(e *engine.Engine) func(ws *runtime.WorkloadSpec, indexes []int) error {
	if e == nil {
		return nil
	}
	return e.GrantDevices
}
