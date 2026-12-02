package stress

import (
	"regexp"
	"strconv"
	"strings"
)

// The parser reads the output of stress-ng V0.20.01 (the release the
// Dockerfile builds) run with --metrics-brief, as captured on a real node
// (testdata/captured-*.txt):
//
//	stress-ng: metrc: [1] cpu               12436      5.00      9.96      0.01      2487.21        1246.87
//	stress-ng: fail:  [12] vm: detected 1 memory error ...
//	stress-ng: info:  [1] passed: 3: cpu (2) vm (1)
//	stress-ng: info:  [1] failed: 1: vm (1)
//	stress-ng: info:  [1] metrics untrustworthy: 0
//	stress-ng: info:  [1] successful run completed in 5.33 secs
//	stress-ng: info:  [1] unsuccessful run completed in 5.33 secs
//
// The metrics row is: stressor, bogo ops, real, usr and sys time (s), bogo
// ops/s over real time and over usr+sys time.
var (
	metricRow  = regexp.MustCompile(`^stress-ng: metrc:\s+\[\d+\]\s+([a-z][a-z0-9-]*)\s+(\d+)\s+([0-9.]+)\s+([0-9.]+)\s+([0-9.]+)\s+([0-9.]+)\s+([0-9.]+)\s*$`)
	summary    = regexp.MustCompile(`^stress-ng: info:\s+\[\d+\]\s+(passed|failed|skipped):\s+(\d+)(?::\s*(.*))?$`)
	untrusted  = regexp.MustCompile(`^stress-ng: info:\s+\[\d+\]\s+metrics untrustworthy:\s+(\d+)`)
	completed  = regexp.MustCompile(`^stress-ng: info:\s+\[\d+\]\s+(successful|unsuccessful) run completed`)
	failLine   = regexp.MustCompile(`^stress-ng: (fail|error):\s+(.*)$`)
	stressorIn = regexp.MustCompile(`([a-z][a-z0-9-]*)\s+\((\d+)\)`)
)

// Metric is one stressor's metrics row.
type Metric struct {
	Stressor     string
	BogoOps      int64
	RealSeconds  float64
	BogoOpsPerS  float64
	BogoOpsPerST float64
}

// Report is what stress-ng printed.
type Report struct {
	Metrics []Metric
	// Passed and Failed are stressor names by outcome (with instances).
	Passed, Failed map[string]int
	// Untrustworthy is the count of stressors whose metrics are not to be
	// trusted.
	Untrustworthy int
	// Completed is set when the closing line was printed; Successful says
	// which.
	Completed, Successful bool
	// Problems are fail and error lines, first ones first.
	Problems []string
}

const maxProblems = 5

// Parser reads stress-ng's output line by line.
type Parser struct{ r Report }

// NewParser returns an empty parser.
func NewParser() *Parser {
	return &Parser{r: Report{Passed: map[string]int{}, Failed: map[string]int{}}}
}

// Line reads one line.
func (p *Parser) Line(line string) {
	line = strings.TrimRight(line, " \r")
	if m := metricRow.FindStringSubmatch(line); m != nil {
		ops, _ := strconv.ParseInt(m[2], 10, 64)
		real, _ := strconv.ParseFloat(m[3], 64)
		rate, _ := strconv.ParseFloat(m[6], 64)
		rateT, _ := strconv.ParseFloat(m[7], 64)
		p.r.Metrics = append(p.r.Metrics, Metric{Stressor: m[1], BogoOps: ops, RealSeconds: real, BogoOpsPerS: rate, BogoOpsPerST: rateT})
		return
	}
	if m := summary.FindStringSubmatch(line); m != nil {
		var into map[string]int
		switch m[1] {
		case "passed":
			into = p.r.Passed
		case "failed":
			into = p.r.Failed
		default:
			return
		}
		for _, s := range stressorIn.FindAllStringSubmatch(m[3], -1) {
			n, _ := strconv.Atoi(s[2])
			into[s[1]] += n
		}
		return
	}
	if m := untrusted.FindStringSubmatch(line); m != nil {
		p.r.Untrustworthy, _ = strconv.Atoi(m[1])
		return
	}
	if m := completed.FindStringSubmatch(line); m != nil {
		p.r.Completed, p.r.Successful = true, m[1] == "successful"
		return
	}
	if m := failLine.FindStringSubmatch(line); m != nil && len(p.r.Problems) < maxProblems {
		p.r.Problems = append(p.r.Problems, strings.TrimSpace(m[2]))
	}
}

// Report is what was read.
func (p *Parser) Report() Report { return p.r }
