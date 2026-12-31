package computecontainer

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// largestFleet is the platform's largest site: a thousand nodes of eight cards.
func largestFleet() []Node {
	nodes := make([]Node, 1000)
	for i := range nodes {
		nodes[i] = node(uint(i+1), i%9, 8-i%9)
		nodes[i].UUID, nodes[i].Name = fmt.Sprint("uuid-", i), fmt.Sprint("node-", i)
	}
	return nodes
}

// BenchmarkCandidatesLargestFleet is what one start costs besides the store.
func BenchmarkCandidatesLargestFleet(b *testing.B) {
	nodes, p := largestFleet(), open()
	for b.Loop() {
		Candidates(p, nodes, ccrow.Want{Vendor: "nvidia", Model: "H200", Count: 4}, Files{}, nil)
	}
}

func BenchmarkOffersLargestFleet(b *testing.B) {
	nodes, p := largestFleet(), open()
	for b.Loop() {
		offers(p, nodes, nil, false)
	}
}
