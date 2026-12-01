package main

import "gpuworks.ai/gpuworks/apps/internal/runkit"

// Burner is one accelerator backend of the burn job: it finds the devices
// visible to the job, says how to run its stress tool on them and reads the
// tool's output. Everything vendor-specific lives behind it; the job and the
// verdict only see a BurnReport. Adding a vendor is adding a Burner to the
// list main passes to the job.
type Burner interface {
	runkit.Backend
	// Command is the tool run for p on devices.
	Command(p Params, devices []runkit.Device) runkit.Command
	// NewParser reads one run's output.
	NewParser() OutputParser
}

// OutputParser reads the tool's output line by line.
type OutputParser interface {
	Line(line string)
	Report() BurnReport
}

// BurnReport is what a backend read from its tool's output.
type BurnReport struct {
	// Tested is the number of devices the tool's final report covers; nil
	// when the output has no final report (cut short, or the tool failed).
	Tested *int
	// GPUs are the devices the output speaks of, by index.
	GPUs []GPUReport
	// Problems are error lines of the tool, first ones first.
	Problems []string
}

// GPUReport is what the output says about one device.
type GPUReport struct {
	Index int
	// Verdict is the tool's final word on the device (VerdictOK,
	// VerdictFaulty) or empty when it gave none.
	Verdict string
	// Errors is the number of faulty results the tool counted over the run.
	Errors int64
	// Died is set when the tool reported the device's worker dead.
	Died bool
	// Iterations is the work the device completed.
	Iterations int64
	// PeakTempC is the highest temperature reported; nil when none was.
	PeakTempC *int
	// GflopsPeak and GflopsMean are over the progress samples with work.
	GflopsPeak float64
	GflopsMean float64
}

// Verdicts a tool gives a device.
const (
	VerdictOK     = "OK"
	VerdictFaulty = "FAULTY"
)
