// Package computecontainer is the service of compute containers (ADR 0173): it
// checks requests, picks the nodes a start may use, tells nodes what to run,
// and moves compute containers on by itself (the queue for cards, the idle
// stop). It keeps no state of its own that a restart would lose; the rows and
// the claims are the store's.
package computecontainer
