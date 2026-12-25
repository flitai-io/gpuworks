package accounts

// Origin is where an HTTP request that reached a module came from: its request
// id, the client address resolved under the server's trusted proxy rules, the
// socket peer address when different, and the request's audit mark.
type Origin struct {
	RequestID, ClientAddr, PeerAddr string
	// Mark is the request's audit mark, made by the core; a module leaves it
	// nil.
	Mark interface{ Recorded() bool }
}
