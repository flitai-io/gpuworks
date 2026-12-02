package nccl

import "gpuworks.ai/gpuworks/apps/acceptance/internal/kit"

// Tester is one accelerator backend of the communication test: it finds
// the devices visible to the job, says how to run its collective benchmark
// on them as one process of the run, and reads the benchmark's output.
// NVIDIA's is nccl-tests; AMD's rccl-tests and Ascend's HCCL tests would be
// further Testers, added to the list main passes to the job.
type Tester interface {
	kit.Backend
	// Command is the benchmark run for p as process w.Rank of w on devices.
	Command(p Params, w World, devices []kit.Device) kit.Command
	// NewParser reads one run's output.
	NewParser() OutputParser
}

// OutputParser reads the benchmark's output line by line.
type OutputParser interface {
	Line(line string)
	Report() TestReport
}

// TestReport is what a backend read from its benchmark's output.
type TestReport struct {
	// Version is the benchmark's version line, if it printed one.
	Version string
	// Ranks are the devices the benchmark says it uses.
	Ranks []RankDevice
	// Rows are the results table, in the order printed.
	Rows []Row
	// OutOfBounds is the benchmark's count of results with wrong values;
	// nil when it did not print one.
	OutOfBounds *int64
	// AvgBusBandwidthGBs is the average bus bandwidth over the table, GB/s;
	// nil when not printed.
	AvgBusBandwidthGBs *float64
	// Concluded is set when the benchmark printed its closing line.
	Concluded bool
	// Problems are error lines of the benchmark, first ones first.
	Problems []string
	// Transports counts the channels NCCL reported by transport (NET/IB,
	// NET/Socket, P2P, SHM), when NCCL_DEBUG=INFO prints them.
	Transports map[string]int
}

// RankDevice is one device line of the benchmark: which GPU of which host
// holds a rank.
type RankDevice struct {
	Rank   int    `json:"rank"`
	Host   string `json:"host"`
	Device int    `json:"device"`
	PCI    string `json:"pci,omitempty"`
	Name   string `json:"name"`
}

// Row is one size of the results table.
type Row struct {
	SizeBytes  int64   `json:"size_bytes"`
	Count      int64   `json:"count"`
	Type       string  `json:"type"`
	Redop      string  `json:"redop"`
	Root       int     `json:"root"`
	OutOfPlace Measure `json:"out_of_place"`
	InPlace    Measure `json:"in_place"`
}

// Measure is one half of a row.
type Measure struct {
	TimeUS   float64 `json:"time_us"`
	AlgBWGBs float64 `json:"algbw_gbs"`
	BusBWGBs float64 `json:"busbw_gbs"`
	// Wrong is the number of wrong elements; nil when the data check was off
	// (the table says N/A).
	Wrong *int64 `json:"wrong"`
}

// wrongTotal is the row's wrong elements, out-of-place and in-place.
func (r Row) wrongTotal() int64 {
	var n int64
	for _, w := range []*int64{r.OutOfPlace.Wrong, r.InPlace.Wrong} {
		if w != nil {
			n += *w
		}
	}
	return n
}
