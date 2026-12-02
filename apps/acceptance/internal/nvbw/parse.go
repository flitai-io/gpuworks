package nvbw

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The parser reads `nvbandwidth -j` of NVIDIA/nvbandwidth v0.9 (the
// release the Dockerfile builds; json_output.cpp there):
//
//	{"nvbandwidth": {"version": "v0.9", "error": "...",
//	   "testcases": [{"name": "host_to_device_memcpy_ce",
//	                  "status": "Passed" | "Waived" | "Not Found" | "Error" | "Running",
//	                  "error": "...",
//	                  "bandwidth_description": "memcpy CE CPU(row) -> GPU(column) bandwidth (GB/s)",
//	                  "bandwidth_matrix": [["6.26807", "6.21519"]],   // strings; "N/A" when none
//	                  "sum": 12.48}]}}
//
// A host test has one row (the CPU) and a column per GPU; a device-to-device
// test a row per GPU and a column per peer, "N/A" on the diagonal and for
// pairs without peer access.

// Testcase statuses.
const (
	StatusPassed = "Passed"
	StatusWaived = "Waived"
)

// Testcase is one test's outcome.
type Testcase struct {
	Name   string
	Status string
	Error  string
	// Matrix holds the bandwidths in GB/s; nil cells are N/A.
	Matrix [][]*float64
}

// Report is a run's output read.
type Report struct {
	Version   string
	Error     string
	Testcases []Testcase
}

// ErrNotOutput is returned for output that is not nvbandwidth's JSON.
var ErrNotOutput = errors.New("not nvbandwidth JSON output")

// Parse reads the JSON output. nvbandwidth may print its JSON twice when
// it records an error after the first print; the last document wins.
func Parse(raw []byte) (Report, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	var doc struct {
		NV *struct {
			Version   string `json:"version"`
			Error     string `json:"error"`
			Testcases []struct {
				Name   string     `json:"name"`
				Status string     `json:"status"`
				Error  string     `json:"error"`
				Matrix [][]string `json:"bandwidth_matrix"`
			} `json:"testcases"`
		} `json:"nvbandwidth"`
	}
	var last *Report
	for {
		doc.NV = nil
		if err := dec.Decode(&doc); err != nil {
			break
		}
		if doc.NV == nil {
			continue
		}
		r := Report{Version: doc.NV.Version, Error: doc.NV.Error}
		for _, tc := range doc.NV.Testcases {
			t := Testcase{Name: tc.Name, Status: tc.Status, Error: tc.Error}
			for _, row := range tc.Matrix {
				cells := make([]*float64, len(row))
				for i, s := range row {
					if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && v > 0 {
						cells[i] = &v
					}
				}
				t.Matrix = append(t.Matrix, cells)
			}
			r.Testcases = append(r.Testcases, t)
		}
		last = &r
	}
	if last == nil {
		return Report{}, ErrNotOutput
	}
	return *last, nil
}

// Testcase returns the test named name.
func (r Report) Testcase(name string) (Testcase, bool) {
	for _, t := range r.Testcases {
		if t.Name == name {
			return t, true
		}
	}
	return Testcase{}, false
}

// Column is the value of a host test for GPU i (row 0, column i).
func (t Testcase) Column(i int) (float64, bool) {
	if len(t.Matrix) == 0 || i >= len(t.Matrix[0]) || t.Matrix[0][i] == nil {
		return 0, false
	}
	return *t.Matrix[0][i], true
}

// RowMin is the lowest bandwidth of GPU i to any peer in a device test.
func (t Testcase) RowMin(i int) (float64, bool) {
	if i >= len(t.Matrix) {
		return 0, false
	}
	found, low := false, 0.0
	for _, v := range t.Matrix[i] {
		if v != nil && (!found || *v < low) {
			found, low = true, *v
		}
	}
	return low, found
}

func (t Testcase) String() string { return fmt.Sprintf("%s (%s)", t.Name, t.Status) }
