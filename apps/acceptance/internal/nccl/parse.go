package nccl

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The parser reads the output of NVIDIA/nccl-tests as printed by
// src/util.cu at v2.22.0 (commit 826b3e67e00e479cba37196806a5e310bf1adb20,
// the one the Dockerfile builds), run with the arguments ncclTester passes
// (no -I per-iteration timing, no -S timestamps, no -U tuning columns):
//
//   - "# nccl-tests version <v> ..." and "# Collective test starting: ...".
//   - Device lines "#  Rank %2d Group %2d Pid %6d on %10s device %2d
//     [%04x:%02x:%02x] <name>"; a process launched without MPI prints its
//     own.
//   - Results rows, "%12li  %12li  %8s  %6s  %6s" (size, count, type,
//     redop, root) then out-of-place and in-place "  %7s  %6s  %6s  %6g"
//     (time in us, algbw and busbw in GB/s, #wrong), with "N/A" for #wrong
//     when the data check is off. Only rank 0 (the process with
//     NCCL_TESTS_COMM_RANK=0) prints the table and the footer.
//   - Footer "# Out of bounds values : %d OK|FAILED", "# Avg bus bandwidth
//     : %g", "# Collective test concluded: <name>".
//   - Failures: "<host>: Test NCCL failure ...", " .. <host> pid N: Test
//     failure ...", "# error: <ncclGetLastError>".
//
// The process exits non-zero when a value was wrong (testNumResults) or a
// call failed, so the exit code is checked first; the table is still read
// for the record.
var (
	versionLine   = regexp.MustCompile(`^#\s*nccl-tests version\s+(\S+)`)
	deviceLine    = regexp.MustCompile(`^#\s+Rank\s+([0-9]+)\s+Group\s+[0-9]+\s+Pid\s+[0-9]+\s+on\s+(\S+?)\s*device\s+([0-9]+)\s+\[([^\]]*)\]\s+(.+?)\s*$`)
	outOfBounds   = regexp.MustCompile(`^#\s*Out of bounds values\s*:\s*([0-9]+)`)
	avgBusBW      = regexp.MustCompile(`^#\s*Avg bus bandwidth\s*:\s*([-+0-9.eE]+|nan|inf)`)
	concludedLine = regexp.MustCompile(`^#\s*Collective test concluded`)
	// channelLine is an NCCL_DEBUG=INFO line naming the transport of a
	// channel: "... NCCL INFO Channel 00/0 : 0[0] -> 1[1] via NET/Socket/0".
	channelLine = regexp.MustCompile(`NCCL INFO Channel [0-9]+/[0-9]+ : .* via (NET/[A-Za-z]+|[A-Za-z]+)`)
	failureLine = regexp.MustCompile(`(?i)(test (nccl |cuda )?failure|^#\s*error:|invalid|must be set|nccl warn|unhandled|segmentation fault|aborted)`)
)

const maxProblems = 5

type ncclTestsParser struct {
	r TestReport
}

func newNCCLTestsParser() *ncclTestsParser { return &ncclTestsParser{} }

// Line reads one line.
func (p *ncclTestsParser) Line(line string) {
	if m := channelLine.FindStringSubmatch(line); m != nil {
		if p.r.Transports == nil {
			p.r.Transports = map[string]int{}
		}
		p.r.Transports[m[1]]++
		return
	}
	if m := versionLine.FindStringSubmatch(line); m != nil {
		p.r.Version = m[1]
		return
	}
	if m := deviceLine.FindStringSubmatch(line); m != nil {
		rank, _ := strconv.Atoi(m[1])
		dev, _ := strconv.Atoi(m[3])
		p.r.Ranks = append(p.r.Ranks, RankDevice{Rank: rank, Host: m[2], Device: dev, PCI: m[4], Name: m[5]})
		return
	}
	if m := outOfBounds.FindStringSubmatch(line); m != nil {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err == nil {
			p.r.OutOfBounds = &n
		}
		return
	}
	if m := avgBusBW.FindStringSubmatch(line); m != nil {
		if f, err := strconv.ParseFloat(m[1], 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			p.r.AvgBusBandwidthGBs = &f
		}
		return
	}
	if concludedLine.MatchString(line) {
		p.r.Concluded = true
		return
	}
	if row, ok := parseRow(line); ok {
		p.r.Rows = append(p.r.Rows, row)
		return
	}
	if failureLine.MatchString(line) && len(p.r.Problems) < maxProblems {
		p.r.Problems = append(p.r.Problems, strings.TrimSpace(line))
	}
}

// parseRow reads a results row; anything else (NCCL INFO lines interleaved
// with the table, a row cut short) is not one.
func parseRow(line string) (Row, bool) {
	if strings.HasPrefix(strings.TrimSpace(line), "#") {
		return Row{}, false
	}
	f := strings.Fields(line)
	if len(f) != 13 {
		return Row{}, false
	}
	size, err1 := strconv.ParseInt(f[0], 10, 64)
	count, err2 := strconv.ParseInt(f[1], 10, 64)
	root, err3 := strconv.Atoi(f[4])
	if err1 != nil || err2 != nil || err3 != nil || size < 0 || count < 0 {
		return Row{}, false
	}
	oop, ok1 := parseMeasure(f[5:9])
	inp, ok2 := parseMeasure(f[9:13])
	if !ok1 || !ok2 {
		return Row{}, false
	}
	return Row{SizeBytes: size, Count: count, Type: f[2], Redop: f[3], Root: root, OutOfPlace: oop, InPlace: inp}, true
}

func parseMeasure(f []string) (Measure, bool) {
	var m Measure
	var err error
	if m.TimeUS, err = strconv.ParseFloat(f[0], 64); err != nil {
		return m, false
	}
	if m.AlgBWGBs, err = strconv.ParseFloat(f[1], 64); err != nil {
		return m, false
	}
	if m.BusBWGBs, err = strconv.ParseFloat(f[2], 64); err != nil {
		return m, false
	}
	if f[3] != "N/A" {
		// %6g: large counts come as 1.04858e+06.
		w, err := strconv.ParseFloat(f[3], 64)
		if err != nil || w < 0 || math.IsNaN(w) || math.IsInf(w, 0) {
			return m, false
		}
		n := int64(w)
		m.Wrong = &n
	}
	return m, true
}

// Report is the output read so far.
func (p *ncclTestsParser) Report() TestReport { return p.r }
