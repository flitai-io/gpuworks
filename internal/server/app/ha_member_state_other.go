//go:build !linux || !dqlite

package app

// memberState is empty without the replicated database.
type memberState struct{}

func (*memberState) setListenersClosing(bool) {}
func (*memberState) waitLiveListeners()       {}
