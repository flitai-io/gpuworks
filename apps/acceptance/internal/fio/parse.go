package fio

import (
	"bytes"
	"encoding/json"
	"errors"
)

// The parser reads `fio --output-format=json` of fio 3.41 (the release the
// Dockerfile builds), as captured on a real node
// (testdata/captured-psync-direct-1g.json):
//
//	{"fio version": "fio-3.41", "jobs": [
//	   {"jobname": "seq-write", "error": 0, "job_runtime": 2303,
//	    "read":  {"io_bytes": 0, "bw_bytes": 0, "iops": 0, "runtime": 0},
//	    "write": {"io_bytes": 1073741824, "bw_bytes": 466033777, ...}}, ...]}
//
// fio prints warnings ("fio: ...") before the JSON on the same output;
// they are skipped.

// JobResult is one fio job's figures.
type JobResult struct {
	Name string
	// Error is fio's errno for the job; 0 when it ran.
	Error int
	// ReadBps and WriteBps are bytes per second; ReadBytes and WriteBytes
	// what was moved.
	ReadBps, WriteBps     float64
	ReadBytes, WriteBytes int64
	RuntimeMS             int64
}

// Report is fio's output read.
type Report struct {
	Version string
	Jobs    []JobResult
}

// ErrNotOutput is returned for output with no fio JSON report.
var ErrNotOutput = errors.New("not fio JSON output")

// Parse reads the output.
func Parse(raw []byte) (Report, error) {
	i := bytes.IndexByte(raw, '{')
	if i < 0 {
		return Report{}, ErrNotOutput
	}
	var doc struct {
		Version string `json:"fio version"`
		Jobs    []struct {
			Name    string `json:"jobname"`
			Error   int    `json:"error"`
			Runtime int64  `json:"job_runtime"`
			Read    side   `json:"read"`
			Write   side   `json:"write"`
		} `json:"jobs"`
	}
	if err := json.NewDecoder(bytes.NewReader(raw[i:])).Decode(&doc); err != nil || doc.Jobs == nil {
		return Report{}, ErrNotOutput
	}
	r := Report{Version: doc.Version}
	for _, j := range doc.Jobs {
		r.Jobs = append(r.Jobs, JobResult{Name: j.Name, Error: j.Error, ReadBps: j.Read.BW, WriteBps: j.Write.BW,
			ReadBytes: j.Read.IO, WriteBytes: j.Write.IO, RuntimeMS: j.Runtime})
	}
	return r, nil
}

type side struct {
	IO int64   `json:"io_bytes"`
	BW float64 `json:"bw_bytes"`
}

// Job returns the job named name.
func (r Report) Job(name string) (JobResult, bool) {
	for _, j := range r.Jobs {
		if j.Name == name {
			return j, true
		}
	}
	return JobResult{}, false
}
