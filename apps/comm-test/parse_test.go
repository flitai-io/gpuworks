package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Fixtures under testdata/. The issueNN files are nccl-tests output copied
// verbatim from the bodies of upstream issues at
// https://github.com/NVIDIA/nccl-tests/issues/NN, cut to the output:
// 389 is 2.19.6 on two 8xB200 nodes; 290 one 8xH100 node (an older
// version without the closing line); 331 sendrecv with NCCL INFO lines
// inside the table and N/A in-place checks; 131 two GPUs returning wrong
// values (#wrong up to 3.35544e+07, "Out of bounds values : 50 FAILED");
// 287 a NCCL failure before the first row. issue389-cut-mid-table.txt is
// 389 cut inside a row, as a run stopped by SIGTERM leaves it; garbage.txt
// is not nccl-tests output.
func parseFixture(t *testing.T, name string) TestReport {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	p := newNCCLTestsParser()
	w := runkit.NewLineWriter(p.Line)
	for i := 0; i < len(data); i += 11 {
		_, _ = w.Write(data[i:min(i+11, len(data))])
	}
	_ = w.Close()
	return p.Report()
}

func TestParseRealOutputs(t *testing.T) {
	checkOn := Params{Test: "all_reduce", Check: true}
	one := World{Size: 1}
	cases := []struct {
		fixture   string
		params    Params
		world     World
		exitCode  int
		rows      int
		ranks     int
		status    runkit.Status
		reason    string
		avgBusBW  float64 // -1: none
		oob       int64   // -1: none
		concluded bool
	}{
		{"issue389-two-nodes-sixteen-ranks.txt", checkOn, one, 0, 6, 16, runkit.StatusPassed, "", 172.526, 0, true},
		{"issue290-one-node-eight-gpus.txt", checkOn, one, 0, 6, 8, runkit.StatusPassed, "", 439.369, 0, false},
		{"issue331-sendrecv-nccl-info-interleaved.txt", Params{Test: "sendrecv", Check: true}, one, 0, 29, 2, runkit.StatusPassed, "", 24.3607, 0, false},
		// nccl-tests exits non-zero on wrong values; the exit code is what
		// it would have been (testNumResults).
		{"issue131-wrong-values.txt", checkOn, one, 2, 25, 2, runkit.StatusFailed, runkit.ReasonToolExit, 0.498526, 50, false},
		// Wrong values fail the run even if the tool exited 0.
		{"issue131-wrong-values.txt", checkOn, one, 0, 25, 2, runkit.StatusFailed, reasonWrongValues, 0.498526, 50, false},
		{"issue287-nccl-failure.txt", checkOn, one, 3, 0, 2, runkit.StatusFailed, runkit.ReasonToolExit, -1, -1, false},
		{"issue389-cut-mid-table.txt", checkOn, one, 0, 3, 16, runkit.StatusFailed, runkit.ReasonOutputIncomplete, -1, -1, false},
		{"garbage.txt", checkOn, one, 0, 0, 0, runkit.StatusFailed, runkit.ReasonOutputIncomplete, -1, -1, false},
		// A rank other than 0 prints no table; its exit code decides.
		{"garbage.txt", checkOn, World{Size: 2, Rank: 1}, 0, 0, 0, runkit.StatusPassed, "", -1, -1, false},
		{"garbage.txt", checkOn, World{Size: 2, Rank: 1}, 1, 0, 0, runkit.StatusFailed, runkit.ReasonToolExit, -1, -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			rep := parseFixture(t, tc.fixture)
			if len(rep.Rows) != tc.rows || len(rep.Ranks) != tc.ranks || rep.Concluded != tc.concluded {
				t.Fatalf("rows %d ranks %d concluded %v", len(rep.Rows), len(rep.Ranks), rep.Concluded)
			}
			if tc.avgBusBW < 0 && rep.AvgBusBandwidthGBs != nil || tc.avgBusBW >= 0 && (rep.AvgBusBandwidthGBs == nil || *rep.AvgBusBandwidthGBs != tc.avgBusBW) {
				t.Fatalf("avg bus bandwidth %v", rep.AvgBusBandwidthGBs)
			}
			if tc.oob < 0 && rep.OutOfBounds != nil || tc.oob >= 0 && (rep.OutOfBounds == nil || *rep.OutOfBounds != tc.oob) {
				t.Fatalf("out of bounds %v", rep.OutOfBounds)
			}
			status, reason, msg := judge(tc.params, tc.world, rep, tc.exitCode)
			if status != tc.status || reason != tc.reason {
				t.Fatalf("judge = %s %s (%s), want %s %s", status, reason, msg, tc.status, tc.reason)
			}
		})
	}
}

func TestParseRowValues(t *testing.T) {
	rep := parseFixture(t, "issue389-two-nodes-sixteen-ranks.txt")
	last := rep.Rows[5]
	if last.SizeBytes != 17179869184 || last.Count != 4294967296 || last.Type != "float" || last.Redop != "sum" || last.Root != -1 ||
		last.OutOfPlace.TimeUS != 185561 || last.OutOfPlace.AlgBWGBs != 92.58 || last.OutOfPlace.BusBWGBs != 173.59 ||
		*last.OutOfPlace.Wrong != 0 || last.InPlace.BusBWGBs != 173.53 {
		t.Fatalf("row %+v", last)
	}
	if rep.Version != "2.19.6" || rep.Ranks[15].Rank != 15 || rep.Ranks[15].Device != 7 || rep.Ranks[15].Name != "NVIDIA B200" || rep.Ranks[0].Host != "node1" {
		t.Fatalf("version %q ranks %+v", rep.Version, rep.Ranks[15])
	}

	wrong := parseFixture(t, "issue131-wrong-values.txt")
	big := wrong.Rows[len(wrong.Rows)-1]
	if *big.OutOfPlace.Wrong != 33554400 || *big.InPlace.Wrong != 33554400 || big.wrongTotal() != 67108800 {
		t.Fatalf("%%g wrong counts read as %d %d", *big.OutOfPlace.Wrong, *big.InPlace.Wrong)
	}

	sendrecv := parseFixture(t, "issue331-sendrecv-nccl-info-interleaved.txt")
	if sendrecv.Rows[0].InPlace.Wrong != nil || sendrecv.Rows[0].OutOfPlace.Wrong == nil {
		t.Fatalf("N/A not read as unchecked: %+v", sendrecv.Rows[0])
	}

	failed := parseFixture(t, "issue287-nccl-failure.txt")
	if len(failed.Problems) == 0 || !strings.Contains(failed.Problems[0], "Test NCCL failure common.cu:392") {
		t.Fatalf("problems %q", failed.Problems)
	}
}
