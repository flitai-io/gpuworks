package app

// The cards compute containers hold are the platform's, as an instance's are: package
// compute containers says which (Manager.Cards) and the card occupancy asks it beside
// the engine, so their processes are never reported as somebody else's and
// the runtime check never runs on a card one of them uses.

// computeContainerCardsReader returns the cards compute containers hold:
// identities, and device indexes for those whose cards came without one.
type computeContainerCardsReader func() (idents []string, indexes []int)

func (o *cardOccupancy) setComputeContainerCards(read computeContainerCardsReader) {
	o.computeContainerCards.Store(&read)
}

// heldByComputeContainers is what the compute containers hold now; nothing on a
// node without them.
func (o *cardOccupancy) heldByComputeContainers() ([]string, []int) {
	if read := o.computeContainerCards.Load(); read != nil {
		return (*read)()
	}
	return nil, nil
}
