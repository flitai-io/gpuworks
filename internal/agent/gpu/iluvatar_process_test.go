package gpu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/pkg/topoparse"
)

// ixsmi prints process_name as the whole command line, without CSV quoting:
// the comma and quotes in the recorded second row belong to the name.
func TestParseIluvatarComputeProcessesOmitsArgumentsFromReports(t *testing.T) {
	procs, err := parseIluvatarComputeProcesses(readIluvatarFixture(t, "ixsmi-mr-v100-apps.txt"))
	if err != nil || len(procs) != 2 {
		t.Fatalf("parseIluvatarComputeProcesses() = %+v, %v; want 2 processes", procs, err)
	}
	want := ComputeProcess{
		PID:         1235689,
		Name:        "VLLM::EngineCore",
		PCIeBDF:     "0000:3d:00.0",
		MemoryBytes: 23014 << 20,
	}
	if procs[0] != want {
		t.Fatalf("process 0 = %+v, want %+v", procs[0], want)
	}
	if got := procs[1].Name; got != "python3" {
		t.Fatalf("process 1 name = %q", got)
	}
	if procs[1].PID != 1522991 || procs[1].PCIeBDF != "0000:36:00.0" || procs[1].MemoryBytes != 3138<<20 {
		t.Fatalf("process 1 = %+v", procs[1])
	}
}

func TestParseIluvatarComputeProcessesAcceptsOnlyACompleteAnswer(t *testing.T) {
	for _, out := range []string{"", " \n\t\n"} {
		procs, err := parseIluvatarComputeProcesses(out)
		if err != nil || len(procs) != 0 {
			t.Fatalf("empty answer %q = %+v, %v; want no process and no error", out, procs, err)
		}
	}
	cases := map[string]string{
		"valid then truncated": "1, python, 0000:3d:00.0, 10\n2, bad",
		"partial domain":       "7, vllm, 0:3d:00.0, 1",
		"invalid slot":         "7, vllm, 0000:3d:20.0, 1",
		"zero pid":             "0, vllm, 0000:3d:00.0, 1",
		"too few columns":      "7, vllm, 0000:3d:00.0\n",
		"empty pid":            ", vllm, 0000:3d:00.0, 1\n",
		"empty name":           "7, , 0000:3d:00.0, 1\n",
		"short PCI address":    "7, vllm, 3d:00.0, 1\n",
		"bad PCI function":     "7, vllm, 0000:3d:00.8, 1\n",
		"negative memory":      "7, vllm, 0000:3d:00.0, -1\n",
		"unitless requirement": "7, vllm, 0000:3d:00.0, 1 MiB\n",
		"memory overflow":      "7, vllm, 0000:3d:00.0, 9223372036854775807\n",
	}
	for name, out := range cases {
		if procs, err := parseIluvatarComputeProcesses(out); err == nil || procs != nil {
			t.Errorf("%s: parsed %+v, want a refused answer", name, procs)
		}
	}
}

// A malformed row is not a reason to print the command line it carried: the
// error only names the row and the fact that was wrong.
func TestParseIluvatarComputeProcessesKeepsTheCommandLineOutOfErrors(t *testing.T) {
	const secret = "TOKEN=do-not-log"
	_, err := parseIluvatarComputeProcesses(`7, /usr/local/bin/python -c print("` + secret + `"), 0000:3d:00.0, not-a-size`)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("error = %v, want no process command line", err)
	}
}

func TestIluvatarComputeProcessesUsesTheRecordedQuery(t *testing.T) {
	t.Setenv("IXSMI_FIXTURE", filepath.Join(wd(t), "testdata", "ixsmi-mr-v100-apps.txt"))
	useIxsmiCase(t, `#!/bin/sh
[ "$*" = '--query-compute-apps=pid,process_name,gpu_bus_id,used_gpu_memory --format=csv,noheader,nounits' ] || exit 2
echo diagnostic >&2
exec /bin/cat "$IXSMI_FIXTURE"
`)
	ctx, span := WithResultTime(t.Context())
	procs, err := (&IluvatarProber{}).ComputeProcesses(ctx)
	if err != nil || len(procs) != 2 || procs[0].PID != 1235689 {
		t.Fatalf("ComputeProcesses() = %+v, %v", procs, err)
	}
	if span.Began().IsZero() || span.Oldest().Before(span.Began()) {
		t.Fatal("occupancy cannot date the process listing")
	}
	// Some ixsmi builds return argv in the process_name column.
	vendorQueries.Lock()
	defer vendorQueries.Unlock()
	for _, q := range vendorQueries.byKey {
		if strings.Contains(q.out, "import os,time,torch") || strings.Contains(q.okOut, "import os,time,torch") {
			t.Fatal("cached the process command line")
		}
	}
}

func TestIluvatarComputeProcessesUsesTheRecordedIdleHost(t *testing.T) {
	if idle := readIluvatarFixture(t, "ixsmi-mr-v100-duo-idle.txt"); idle != "" {
		t.Fatal("expected the zero-byte idle capture")
	}
	t.Setenv("IXSMI_FIXTURE", filepath.Join(wd(t), "testdata", "ixsmi-mr-v100-duo-idle.txt"))
	useIxsmiCase(t, `#!/bin/sh
[ "$*" = '--query-compute-apps=pid,process_name,gpu_bus_id,used_gpu_memory --format=csv,noheader,nounits' ] || exit 2
exec /bin/cat "$IXSMI_FIXTURE"
`)
	ctx, span := WithResultTime(t.Context())
	procs, err := (&IluvatarProber{}).ComputeProcesses(ctx)
	if err != nil || len(procs) != 0 {
		t.Fatalf("ComputeProcesses() = %+v, %v; want no processes", procs, err)
	}
	if span.Began().IsZero() || span.Oldest().Before(span.Began()) {
		t.Fatal("idle occupancy cannot date the process listing")
	}
}

func TestIluvatarTopologyReadsTheRecordedDuoMatrix(t *testing.T) {
	t.Setenv("IXSMI_FIXTURE", filepath.Join(wd(t), "testdata", "ixsmi-mr-v100-duo-topo-m.txt"))
	useIxsmiCase(t, `#!/bin/sh
[ "$*" = 'topo -m' ] || exit 2
exec /bin/cat "$IXSMI_FIXTURE"
`)
	matrix, err := topoparse.ParseAuto((&IluvatarProber{}).Topology(t.Context()))
	if err != nil || len(matrix.GPUs) != 2 || len(matrix.NUMAGroups[1]) != 2 || matrix.Matrix[0][1].Raw != "INTE" || matrix.Matrix[0][1].Class != topoparse.LinkPIX {
		t.Fatalf("recorded topology = %+v, %v", matrix, err)
	}
	for _, gpu := range matrix.GPUs {
		if gpu.NUMANode != 1 || gpu.CPUAffinity != "32-63,96-127" {
			t.Fatalf("GPU %d = %+v; want NUMA 1 and CPU affinity 32-63,96-127", gpu.Index, gpu)
		}
	}
}

// Hold the command until the caller has observed the timeout, even on a
// loaded test host. The short sleep only limits filesystem polling.
const waitForIxsmiRelease = `
: > "$IXSMI_GATE/entered"
while [ ! -e "$IXSMI_GATE/release" ]; do /bin/sleep 0.005; done
`

func ixsmiGate(t *testing.T) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("IXSMI_GATE", dir)
	release := sync.OnceFunc(func() {
		if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
			t.Errorf("release ixsmi: %v", err)
		}
	})
	t.Cleanup(release)
	return dir, release
}

// After one empty observation, a slow driver can serve that very answer
// again. It must not count towards releasing the card a second time.
func TestIluvatarCannotReleaseACardOnRepeatedCachedAnswers(t *testing.T) {
	queryTimings(t, 3*time.Second, 5*time.Second, time.Minute)
	dir, release := ixsmiGate(t)
	useIxsmiCase(t, `#!/bin/sh
if [ -e "$IXSMI_GATE/slow" ]; then
  /bin/rm "$IXSMI_GATE/slow"
`+waitForIxsmiRelease+`
  echo "77, vllm, 00000000:36:00.0, 3138"
fi
`)
	p := &IluvatarProber{}
	if procs, err := p.ComputeProcesses(t.Context()); err != nil || len(procs) != 0 {
		t.Fatalf("initial empty observation: %v %v", procs, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "slow"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		short, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		procs, err := p.ComputeProcesses(short)
		cancel()
		if err != context.DeadlineExceeded || procs != nil {
			t.Fatalf("reused empty sample %d as a new observation", i+1)
		}
	}
	waitForPath(t, filepath.Join(dir, "entered"))
	poll := listingWaitContext{Context: t.Context(), release: release}
	got, err := ReadComputeProcesses(poll, p)
	if err != nil || !got.Partial || len(got.Processes) != 1 || got.Processes[0].PID != 77 {
		t.Fatalf("lost the new delayed reading: %+v %v", got, err)
	}
	if next, err := p.ComputeProcesses(t.Context()); err != nil || len(next) != 0 {
		t.Fatalf("reused a delayed reading: %v %v", next, err)
	}
}

// A job can start after a slow listing finishes. The next poll must
// observe that job, even if nobody consumed the previous listing.
func TestIluvatarProcessListingAfterTheCallerLeft(t *testing.T) {
	const current = "88, vllm, 0000:3d:00.0, 3138\n"
	for _, tc := range []struct {
		name, delayed  string
		callerDeadline bool
	}{
		{"caller cancelled", "", true},
		{"driver timed out with an empty list", "", false},
		{"driver timed out with another job", "77, vllm, 0000:36:00.0, 3138\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queryTimings(t, 250*time.Millisecond, 5*time.Second, time.Minute)
			listing := filepath.Join(t.TempDir(), "listing")
			t.Setenv("IXSMI_LISTING", listing)
			useIxsmiCase(t, "#!/bin/sh\nexec /bin/cat \"$IXSMI_LISTING\"\n")
			if err := os.WriteFile(listing, []byte(tc.delayed), 0600); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			if tc.callerDeadline {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}
			vendorQueries.Lock()
			driver := vendorBinaryLocked("ixsmi")
			vendorQueries.Unlock()
			p := &IluvatarProber{}
			driver.slot <- struct{}{}
			_, err := p.ComputeProcesses(ctx)
			<-driver.slot
			if (tc.callerDeadline && err != context.DeadlineExceeded) || (!tc.callerDeadline && !IsCLIUnresponsive(err)) {
				t.Fatalf("waiting for busy driver: %v", err)
			}
			waitIdle(t, "ixsmi")
			if err := os.WriteFile(listing, []byte(current), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				got, err := p.ComputeProcesses(t.Context())
				if err != nil || len(got) != 1 || got[0].PID != 88 {
					t.Fatalf("next poll = %v, %v; want the new job with PID 88", got, err)
				}
			}
		})
	}
}

func TestIluvatarRepeatedDriverTimeout(t *testing.T) {
	// A second slow read must not leave the agent permanently blind.
	// Only a real timeout can supply a prior observation, once, and
	// an old empty list cannot establish that a card is still free.
	for _, tc := range []struct {
		name, output string
		wantBusy     bool
	}{
		{"busy", "77, vllm, 0000:36:00.0, 3138", true},
		{"empty", "", false},
		{"malformed", "77, vllm, 0000:36:00.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queryTimings(t, 120*time.Millisecond, 5*time.Second, time.Minute)
			t.Setenv("IXSMI_ANSWER", tc.output)
			useIxsmiCase(t, "#!/bin/sh\necho \"$IXSMI_ANSWER\"\n")
			vendorQueries.Lock()
			driver := vendorBinaryLocked("ixsmi")
			vendorQueries.Unlock()
			p := &IluvatarProber{}
			driver.slot <- struct{}{}
			_, err := p.ComputeProcesses(t.Context())
			<-driver.slot
			if !IsCLIUnresponsive(err) {
				t.Fatalf("first timeout: %v", err)
			}
			waitIdle(t, "ixsmi")
			asked := time.Now()
			driver.slot <- struct{}{}
			got, err := ReadComputeProcesses(t.Context(), p)
			again, againErr := p.ComputeProcesses(t.Context())
			<-driver.slot
			waitIdle(t, "ixsmi")
			if tc.wantBusy {
				if err != nil || len(got.Processes) != 1 || got.Processes[0].PID != 77 || !got.Partial || got.At.IsZero() || !got.At.Before(asked) {
					t.Fatalf("lost or redated a slow reading: %v %v %v", got.Processes, err, got.At)
				}
			} else if !IsCLIUnresponsive(err) || got.Processes != nil {
				t.Fatalf("reported a card free from a late listing: %v %v", got.Processes, err)
			}
			if !IsCLIUnresponsive(againErr) || again != nil {
				t.Fatalf("replayed the same reading twice: %v %v", again, againErr)
			}
		})
	}
}

func TestIluvatarProcessListingWaitsForOtherQueriesOfTheSameCLI(t *testing.T) {
	queryTimings(t, 3*time.Second, 5*time.Second, time.Minute)
	useIxsmiCase(t, "#!/bin/sh\necho 7, python, 0000:3d:00.0, 1\n")
	// Reserve the same slot as inventory and metrics. A process query
	// must wait its turn even though its answer must not be cached.
	vendorQueries.Lock()
	binary := vendorBinaryLocked("ixsmi")
	vendorQueries.Unlock()
	binary.slot <- struct{}{}
	p := &IluvatarProber{}
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := p.ComputeProcesses(short)
	<-binary.slot
	if err != context.DeadlineExceeded {
		t.Fatalf("process query bypassed the busy driver: %v", err)
	}
	got, err := ReadComputeProcesses(t.Context(), p)
	if err != nil || len(got.Processes) != 1 || got.Processes[0].PID != 7 {
		t.Fatalf("query after releasing the driver: %+v, %v", got, err)
	}
}

// Release the in-flight answer when the poll starts waiting on it. A
// pre-closed channel would exercise the discarded-listing path instead.
type listingWaitContext struct {
	context.Context
	release func()
}

func (c listingWaitContext) Done() <-chan struct{} {
	c.release()
	return c.Context.Done()
}

// A driver can collect the rows before a new poll arrives and only
// finish while that poll is waiting. The missing rows cannot free a card.
func TestIluvatarProcessListingAlreadyInFlight(t *testing.T) {
	ready := make(chan struct{})
	started := time.Now().Add(-time.Second)
	sample := &iluvatarProcessSample{
		query: &privateVendorQuery{done: ready},
		began: started,
	}
	p := &IluvatarProber{pendingProcesses: sample}
	poll := listingWaitContext{Context: t.Context(), release: sync.OnceFunc(func() {
		sample.at = time.Now()
		close(ready)
	})}
	got, err := ReadComputeProcesses(poll, p)
	if err != nil || len(got.Processes) != 0 || !got.Partial || !got.Began.Equal(started) {
		t.Fatalf("shared listing = %v, %v, partial = %v, started = %v", got.Processes, err, got.Partial, got.Began)
	}
}

func TestIluvatarOnlyAcceptsAFreshListingFromOnePoll(t *testing.T) {
	useIxsmiCase(t, "#!/bin/sh\necho 7, python, 0000:3d:00.0, 1\n")
	ready := make(chan struct{})
	p := &IluvatarProber{pendingProcesses: &iluvatarProcessSample{
		query: &privateVendorQuery{done: ready},
		at:    time.Now().Add(-2 * vendorQueryMaxAge),
	}}
	ctx, span := WithResultTime(t.Context())
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.ComputeProcesses(cancelled); err != context.Canceled {
		t.Fatalf("cancelled poll: %v", err)
	}
	poll := listingWaitContext{Context: ctx, release: sync.OnceFunc(func() { close(ready) })}
	procs, err := p.ComputeProcesses(poll)
	if err != nil || len(procs) != 1 || procs[0].PID != 7 || !fresh(span.Oldest()) {
		t.Fatalf("expected fresh listing after expired empty answer: %v %v", procs, err)
	}
}

func TestIluvatarConcurrentPollsCanWaitOrCancel(t *testing.T) {
	queryTimings(t, 150*time.Millisecond, 3*time.Second, time.Minute)
	useIxsmiCase(t, "#!/bin/sh\necho 7, python, 0000:3d:00.0, 1\n")
	vendorQueries.Lock()
	b := vendorBinaryLocked("ixsmi")
	vendorQueries.Unlock()
	b.slot <- struct{}{}
	p := &IluvatarProber{}
	first, _, err := p.processListing()
	if err != nil {
		<-b.slot
		t.Fatal(err)
	}
	second, _, err := p.processListing()
	if second != first || err != nil {
		<-b.slot
		t.Fatal("competing reads started another listing")
	}
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, cancelErr := p.ComputeProcesses(short)
	_, slowErr := p.ComputeProcesses(t.Context())
	slow := VendorCLISlow("ixsmi")
	<-b.slot
	if cancelErr != context.DeadlineExceeded || !IsCLIUnresponsive(slowErr) || !slow {
		t.Fatalf("cancel=%v queue=%v slow=%t", cancelErr, slowErr, slow)
	}
	got, err := ReadComputeProcesses(t.Context(), p)
	if err != nil || len(got.Processes) != 1 || got.Processes[0].PID != 7 || VendorCLISlow("ixsmi") {
		t.Fatalf("after release: %+v %v", got, err)
	}
}

func TestIluvatarComputeProcessesReportsACLIFailure(t *testing.T) {
	useIxsmiCase(t, "#!/bin/sh\necho 7, python, 0000:3d:00.0, 1\nexit 3\n")
	if procs, err := (&IluvatarProber{}).ComputeProcesses(t.Context()); err == nil || procs != nil {
		t.Fatalf("ComputeProcesses() = %+v, %v; want the CLI failure", procs, err)
	}
}

func TestIluvatarUnavailableProcessMemoryStillHoldsCard(t *testing.T) {
	for _, memory := range []string{"N/A", "[N/A]"} {
		processes, err := parseIluvatarComputeProcesses("12, python, 0000:3d:00.0, " + memory)
		if err != nil || len(processes) != 1 || processes[0].MemoryBytes != 0 || processes[0].PID != 12 {
			t.Fatalf("memory %s: %v %v", memory, processes, err)
		}
	}
}

func TestIluvatarSDKTracksIxsmiHealth(t *testing.T) {
	withHostRoot(t, "/usr/local/corex/bin/ixsmi", "/usr/bin/env")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	queryTimings(t, 80*time.Millisecond, 5*time.Second, time.Minute)
	gate, release := ixsmiGate(t)
	script := "#!/bin/sh\n" + waitForIxsmiRelease + "echo 5.0.0\n"
	if err := os.WriteFile(filepath.Join(dir, "nsenter"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	(&IluvatarProber{}).DriverVersion(t.Context())
	waitForPath(t, filepath.Join(gate, "entered"))
	if !VendorCLISlow("ixsmi") || VendorCLISlow("env") {
		t.Fatal("slow SDK query attributed to wrong binary")
	}
	release()
	waitIdle(t, "ixsmi")
	vendorQueries.Lock()
	defer vendorQueries.Unlock()
	for _, query := range vendorQueries.byKey {
		if query.running != nil {
			t.Fatal("the SDK query was still running after waiting for ixsmi")
		}
	}
}
