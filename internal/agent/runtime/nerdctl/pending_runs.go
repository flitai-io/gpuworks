package nerdctl

import "sync"

// pendingRuns are the runs whose CLI, or the cleanup after it, has not
// finished. A run that was given up on removes the container it made once its
// CLI returns (runtime.RunDetached); until then what an inspection finds under
// the name is not there to stay, and nobody may take it for theirs.
type pendingRuns struct {
	mu    sync.Mutex
	names map[string]int
}

// begin notes a run of name; the answer is called when it is over.
func (p *pendingRuns) begin(name string) func(string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.names == nil {
		p.names = map[string]int{}
	}
	p.names[name]++
	return func(string, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.names[name]--; p.names[name] <= 0 {
			delete(p.names, name)
		}
	}
}

func (p *pendingRuns) pending(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.names[name] > 0
}
