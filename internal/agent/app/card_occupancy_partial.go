package app

import (
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A reused PID with a different name is a new process. Memory is an
// observation of the process and plays no part in its identity.
type processID struct {
	pid  int
	name string
}

func processKey(p proto.CardProcess) processID {
	return processID{p.PID, p.Name}
}

type processSet map[processID]bool

// Bound the history carried from poll to poll during a prolonged outage.
// 64 typical process rows cost about 4 KiB per card in the status report.
// A complete reading always reports every holder, regardless of this budget.
const partialProcessLimit = 64

// A synthetic holder for known external processes that no longer fit.
// Keep it distinct from a wholly anonymous estimate, including on disk.
// The ellipsis denotes omitted rows and never identifies a live PID.
func omittedForeignProcesses() proto.CardProcess {
	return proto.CardProcess{Name: "…"}
}

func (u cardUsage) overflowCharge(omitted []proto.CardProcess, previous processSet) proto.CardProcess {
	for _, p := range omitted {
		if p == omittedForeignProcesses() || (p.PID > 0 && !u.unconfirmedForeign(p) && !previous[processKey(p)]) {
			return omittedForeignProcesses()
		}
	}
	return proto.CardProcess{}
}

// Only the accumulated history is limited. The last row on overflow has
// neither PID nor bytes, so it blocks sharing under ADR 0068 even after a
// restart. A complete list replaces the estimate or starts normal release.
func (u *cardUsage) limitPartialHistory(previous processSet) {
	if len(u.foreign) > partialProcessLimit {
		bounded := make([]proto.CardProcess, partialProcessLimit)
		n := copy(bounded[:partialProcessLimit-1], u.foreign)
		bounded[n] = u.overflowCharge(u.foreign[n:], previous)
		u.foreign = bounded
	}
	// A guess matters only while its worker or charge can be matched.
	// Rebuild the set without mutating the preceding round's maps.
	if len(previous) == 0 && len(u.guessed) == 0 {
		return
	}
	kept := make(processSet)
	keep := func(key processID) {
		if previous[key] || u.guessed[key] {
			kept[key] = true
		}
	}
	for key := range u.own {
		keep(key)
	}
	for _, p := range u.foreign {
		keep(processKey(p))
	}
	u.guessed = kept
}

// Filter first: the same worker can hold memory on several devices.
// Deduplicate before either counting worker slots or looking up ancestry.
func cardProcesses(card proto.GPUInfo, procs []gpu.ComputeProcess) []proto.CardProcess {
	var rows []proto.CardProcess
	for _, p := range procs {
		if p.OnCard(card.PCIeBDF, card.Index) {
			rows = append(rows, proto.CardProcess{PID: p.PID, Name: p.Name, MemoryBytes: p.MemoryBytes})
		}
	}
	return mergePartialProcesses(nil, rows)
}

// A partial list can add a holder or raise its charge. It cannot remove a
// holder, lower its charge, or establish that unknown memory is shareable.
func mergePartialProcesses(previous, current []proto.CardProcess) []proto.CardProcess {
	if len(previous)+len(current) < 2 {
		return append(append([]proto.CardProcess(nil), previous...), current...)
	}
	// Zeroed PIDs can represent distinct processes (including after a
	// reboot). Match the nth occurrence across lists, never within one.
	type rowKey struct {
		processID
		occurrence int
	}
	index := make(map[rowKey]int, len(previous)+len(current))
	merged := make([]proto.CardProcess, 0, len(previous)+len(current))
	for _, batch := range [][]proto.CardProcess{previous, current} {
		anonymous := make(map[processID]int)
		for _, p := range batch {
			key := rowKey{processID: processKey(p)}
			if p.PID <= 0 {
				anonymous[key.processID]++
				key.occurrence = anonymous[key.processID]
			}
			i, seen := index[key]
			if !seen {
				index[key] = len(merged)
				merged = append(merged, p)
				continue
			}
			old := merged[i].MemoryBytes
			if old <= 0 || p.MemoryBytes <= 0 {
				merged[i].MemoryBytes = 0
			} else {
				merged[i].MemoryBytes = max(old, p.MemoryBytes)
			}
		}
	}
	return merged
}
