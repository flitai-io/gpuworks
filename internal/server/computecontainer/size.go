package computecontainer

import (
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The CPU and memory of a compute container go by its cards, not by the node:
// the same request is the same size everywhere. CPU is shared when a node has
// less than its containers may use; memory cannot be, so a claim takes no more
// of it than the node has (ccrow.Candidate.NodeMemoryBytes).

// The least a request may ask for.
const (
	minCPUMillis   = 100
	minMemoryBytes = 512 << 20
)

// requestedSize is the size a request asks for, nothing for the site's own.
func requestedSize(req *dto.ComputeContainerSize) (ccrow.Size, error) {
	if req == nil {
		return ccrow.Size{}, nil
	}
	switch {
	case req.CPUMillis != 0 && req.CPUMillis < minCPUMillis:
		return ccrow.Size{}, invalid("size.cpu_millis", ReasonRange)
	case req.MemoryBytes != 0 && req.MemoryBytes < minMemoryBytes:
		return ccrow.Size{}, invalid("size.memory_bytes", ReasonRange)
	}
	return ccrow.Size{CPUMillis: req.CPUMillis, MemoryBytes: req.MemoryBytes}, nil
}

// defaultSize is what count cards of cardMemory bytes each bring along, or
// what a compute container without cards gets.
func defaultSize(p ccrow.Policy, count int, cardMemory int64) ccrow.Size {
	if count == 0 {
		return ccrow.Size{CPUMillis: p.CPUOnlyMillis, MemoryBytes: p.CPUOnlyMemoryBytes}
	}
	perCard := max(cardMemory*int64(p.MemoryPercent)/100, p.MinMemoryBytesPerCard)
	return ccrow.Size{CPUMillis: p.CPUMillisPerCard * int64(count), MemoryBytes: perCard * int64(count)}
}

// maxSize is the most a user may ask for where the site gives normal.
func maxSize(p ccrow.Policy, normal ccrow.Size) ccrow.Size {
	percent := int64(p.MaxSizePercent)
	return ccrow.Size{CPUMillis: normal.CPUMillis * percent / 100, MemoryBytes: normal.MemoryBytes * percent / 100}
}

// usable is what a node gives all its compute containers together.
func usable(p ccrow.Policy, node Node) ccrow.Size {
	percent := int64(100 - p.ReservePercent)
	return ccrow.Size{CPUMillis: node.CPUMillis * percent / 100, MemoryBytes: node.MemoryBytes * percent / 100}
}

// size is what want gets on node, or why the node cannot give it.
func size(p ccrow.Policy, node Node, want ccrow.Want) (ccrow.Size, string) {
	room := usable(p, node)
	if room.CPUMillis <= 0 || room.MemoryBytes <= 0 {
		return ccrow.Size{}, NodeUnmeasured
	}
	if want.Machine {
		return room, "" // no other compute container has room beside it, with cards or without
	}
	var cardMemory int64
	for _, c := range node.Cards {
		if want.Count > 0 && want.Matches(c.Vendor, c.Model) {
			cardMemory = c.MemoryBytes
			break
		}
	}
	got := defaultSize(p, want.Count, cardMemory)
	most := maxSize(p, got)
	if want.Size.CPUMillis > 0 {
		got.CPUMillis = want.Size.CPUMillis
	}
	if want.Size.MemoryBytes > 0 {
		got.MemoryBytes = want.Size.MemoryBytes
	}
	switch {
	case got.CPUMillis > most.CPUMillis || got.MemoryBytes > most.MemoryBytes:
		return ccrow.Size{}, NodeSizeLimit
	case got.MemoryBytes > room.MemoryBytes:
		return ccrow.Size{}, NodeMemory
	}
	got.CPUMillis = min(got.CPUMillis, room.CPUMillis)
	return got, ""
}

func showSize(s ccrow.Size) dto.ComputeContainerSize {
	return dto.ComputeContainerSize{CPUMillis: s.CPUMillis, MemoryBytes: s.MemoryBytes}
}
