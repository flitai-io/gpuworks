package gpu

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
)

// ComputeProcess is a compute process the vendor tool lists on a card.
type ComputeProcess struct {
	PID  int
	Name string
	// PCIeBDF is the card's address as the vendor tool prints it.
	PCIeBDF string
	// MemoryBytes is what the process holds on the card, 0 when the tool
	// does not report it.
	MemoryBytes int64
	// CardIndex, when HasCardIndex is set, is the device index the tool
	// named the card by when it printed no PCI address: a UB-attached
	// Ascend chip has Bus-Id "NA", but its npu-smi process row still says
	// which NPU (device index) the process is on.
	CardIndex    int
	HasCardIndex bool
}

// ComputeProcessLister is implemented by probers whose vendor tool lists the
// compute processes on each card. Doctor uses it to name what must stop
// before a card can be reset. A lister may return known processes together
// with ErrPartialProcessList; those entries prove only that the returned
// processes exist, not that no other process exists. Consumers should read
// through ReadComputeProcesses.
type ComputeProcessLister interface {
	ComputeProcesses(ctx context.Context) ([]ComputeProcess, error)
}

// ErrPartialProcessList means ComputeProcesses could not establish a complete
// process list, including when an observation arrived late or the returned
// list is empty. Processes returned alongside it, possibly none, are still
// evidence that those processes exist; the absence of other rows is not
// evidence that none exist.
var ErrPartialProcessList = errors.New("incomplete GPU process list")

// ProcessList is one compute-process listing and the span over which it was
// observed. Partial is set when the lister returned ErrPartialProcessList.
type ProcessList struct {
	Processes []ComputeProcess
	Partial   bool
	Began     time.Time
	At        time.Time
}

// ReadComputeProcesses reads one process listing through the common timing
// wrapper. A lister may return both processes and ErrPartialProcessList to
// report known processes without claiming the list is complete.
func ReadComputeProcesses(ctx context.Context, lister ComputeProcessLister) (ProcessList, error) {
	listCtx, times := WithResultTime(ctx)
	procs, err := lister.ComputeProcesses(listCtx)
	partial := errors.Is(err, ErrPartialProcessList)
	if err != nil && !partial {
		return ProcessList{}, err
	}
	list := ProcessList{Processes: procs, Partial: partial, Began: times.Began(), At: times.Oldest()}
	// The inner timer isolates this listing. Its age also contributes to
	// any aggregate observation that requested it.
	RecordResultSpan(ctx, list.Began, list.At)
	return list, nil
}

// ComputeProcesses lists compute processes via ppu-smi.
func (p *PPUProber) ComputeProcesses(ctx context.Context) ([]ComputeProcess, error) {
	return queryComputeProcesses(ctx, runPPU, "pci.bus_id", "used_memory")
}

// ComputeProcesses lists compute processes via nvidia-smi.
func (p *SMIProber) ComputeProcesses(ctx context.Context) ([]ComputeProcess, error) {
	return queryComputeProcesses(ctx, p.query, "gpu_bus_id", "used_gpu_memory")
}

func queryComputeProcesses(
	ctx context.Context, query func(context.Context, ...string) (string, error),
	bus, memory string,
) ([]ComputeProcess, error) {
	fields := "--query-compute-apps=pid,process_name," + bus
	const format = "--format=csv,noheader,nounits"
	out, err := query(ctx, fields+","+memory, format)
	if err != nil && !IsCLIUnresponsive(err) && ctx.Err() == nil {
		// Older drivers can still identify a holder without reporting its memory.
		out, err = query(ctx, fields, format)
	}
	if err != nil {
		return nil, err
	}
	return parseComputeProcesses(out), nil
}

// parseComputeProcesses reads "pid, process name, bus id" rows, optionally
// followed by the memory in MiB. A process name may itself contain a comma,
// so the pid comes first, the address and any memory from the end, and
// everything between is the name.
func parseComputeProcesses(out string) []ComputeProcess {
	var procs []ComputeProcess
	for _, line := range strings.Split(out, "\n") {
		f := splitCSV(line)
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		last := len(f) - 1
		var memoryBytes int64
		// The memory column is present only when it was asked for, and
		// reads "[N/A]" on a card that does not account for it.
		if mib, err := strconv.ParseInt(strings.TrimSpace(f[last]), 10, 64); err == nil && last >= 3 {
			memoryBytes = mib << 20
			last--
		} else if last >= 3 && (f[last] == "N/A" || strings.HasPrefix(f[last], "[")) {
			last--
		}
		procs = append(procs, ComputeProcess{
			PID:         pid,
			Name:        strings.Join(f[1:last], ", "),
			PCIeBDF:     f[last],
			MemoryBytes: memoryBytes,
		})
	}
	return procs
}

// SameBDF reports whether two PCI addresses name the same function, however
// many domain digits each tool prints ("00000000:7E:00.0" and "0000:7e:00.0").
func SameBDF(a, b string) bool {
	return a != "" && accelerator.NormalizeBDF(a) == accelerator.NormalizeBDF(b)
}

// OnCard reports whether this process runs on the card identified by bdf and
// index. When the card has a PCI address, matching is by that address. A card
// the tool lists without one (a UB-attached Ascend chip) has none to match,
// so the process is matched by the device index the listing named it by;
// without that index the process belongs to no card. Matching only by the
// shared empty address would attribute every addressless process to every
// addressless card.
func (p ComputeProcess) OnCard(bdf string, index int) bool {
	if accelerator.NormalizeBDF(bdf) != "" {
		return SameBDF(p.PCIeBDF, bdf)
	}
	return p.HasCardIndex && index >= 0 && p.CardIndex == index
}
