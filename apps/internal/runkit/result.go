package runkit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A job's result file (docs/reference/app-format.md, "Result file"): what
// a job may write to $GPUWORKS_RESULT_FILE before it exits, for the
// platform to show beside the run. The exit code stays the run's verdict.
// This writer depends on the standard library only; the platform checks
// what it writes against docs/reference/app-result.schema.json.
const (
	// EnvResultFile names the file; empty outside the platform.
	EnvResultFile = "GPUWORKS_RESULT_FILE"
	// EnvGPUIndexes are the host indexes of the job's cards, comma
	// separated, in the order the container sees them.
	EnvGPUIndexes = "GPUWORKS_GPU_INDEXES"
	// EnvNodeName is the name of the node the job runs on.
	EnvNodeName = "GPUWORKS_NODE_NAME"
)

// Verdicts and check statuses of a result file.
const (
	VerdictPass = "pass"
	VerdictWarn = "warn"
	VerdictFail = "fail"

	CheckPass = "pass"
	CheckWarn = "warn"
	CheckFail = "fail"
	CheckSkip = "skip"
	CheckNA   = "na"
)

// Text is a string in the console's languages; ZH may be empty.
type Text struct {
	EN string `json:"en"`
	ZH string `json:"zh,omitempty"`
}

// Result is a result file, schema 1.
type Result struct {
	Schema   int       `json:"schema"`
	Verdict  string    `json:"verdict"`
	Headline *Headline `json:"headline,omitempty"`
	Checks   []Check   `json:"checks,omitempty"`
}

// Headline is the run's one figure.
type Headline struct {
	Label Text    `json:"label"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
}

// Check is one finding; Entity says what it is about (a card by its HOST
// index, HostGPUIndex).
type Check struct {
	ID      string            `json:"id"`
	Status  string            `json:"status"`
	Entity  *Entity           `json:"entity,omitempty"`
	Code    string            `json:"code,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
	Metrics []Metric          `json:"metrics,omitempty"`
	Title   *Text             `json:"title,omitempty"`
}

// Entity is what a check is about: Kind node, gpu or link.
type Entity struct {
	Kind     string `json:"kind"`
	GPUIndex *int   `json:"gpu_index,omitempty"`
}

// GPU is the entity of a card by its host index.
func GPU(hostIndex int) *Entity { return &Entity{Kind: "gpu", GPUIndex: &hostIndex} }

// Node is the entity of the node.
func Node() *Entity { return &Entity{Kind: "node"} }

// Metric is one measured value.
type Metric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
}

// HostGPUIndex is the host index of the card the container sees at index
// i, read from $GPUWORKS_GPU_INDEXES; i itself outside the platform or
// when the list does not name it.
func HostGPUIndex(lookup func(string) (string, bool), i int) int {
	raw, _ := lookup(EnvGPUIndexes)
	parts := strings.Split(raw, ",")
	if raw == "" || i < 0 || i >= len(parts) {
		return i
	}
	host, err := strconv.Atoi(strings.TrimSpace(parts[i]))
	if err != nil {
		return i
	}
	return host
}

// WriteResult writes r to $GPUWORKS_RESULT_FILE, atomically (a temporary
// file in the same directory, then a rename), with schema 1. Outside the
// platform, with no file named, it writes nothing.
func WriteResult(lookup func(string) (string, bool), r Result) error {
	path, _ := lookup(EnvResultFile)
	if path == "" {
		return nil
	}
	r.Schema = 1
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".result-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
