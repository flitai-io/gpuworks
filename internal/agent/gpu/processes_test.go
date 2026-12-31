package gpu

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

type stubComputeProcessLister struct {
	procs []ComputeProcess
	err   error
	began time.Time
	at    time.Time
	calls int
}

func (l *stubComputeProcessLister) ComputeProcesses(ctx context.Context) ([]ComputeProcess, error) {
	l.calls++
	RecordResultSpan(ctx, l.began, l.at)
	return l.procs, l.err
}

func TestReadComputeProcessesPreservesOlderParentSpan(t *testing.T) {
	ctx, outer := WithResultTime(t.Context())
	now := time.Now()
	began, at := now.Add(-time.Hour), now.Add(-time.Minute)
	RecordResultSpan(ctx, began, at)
	list, err := ReadComputeProcesses(ctx, &stubComputeProcessLister{began: now, at: now})
	if err != nil || !list.Began.Equal(now) || !list.At.Equal(now) || !outer.Began().Equal(began) || !outer.Oldest().Equal(at) {
		t.Fatalf("list = %+v, error = %v, parent span = %v to %v", list, err, outer.Began(), outer.Oldest())
	}
}

func TestReadComputeProcesses(t *testing.T) {
	began := time.Now().Add(-time.Minute)
	at := began.Add(3 * time.Second)
	proc := ComputeProcess{PID: 42, Name: "python", PCIeBDF: "0000:3f:00.0"}
	realErr := errors.New("nvidia-smi failed")

	cases := []struct {
		name    string
		procs   []ComputeProcess
		err     error
		want    ProcessList
		wantErr error
	}{
		{
			name:  "complete",
			procs: []ComputeProcess{proc},
			want:  ProcessList{Processes: []ComputeProcess{proc}, Began: began, At: at},
		},
		{
			name:  "partial with data",
			procs: []ComputeProcess{proc},
			err:   ErrPartialProcessList,
			want:  ProcessList{Processes: []ComputeProcess{proc}, Partial: true, Began: began, At: at},
		},
		{
			name: "partial without rows",
			err:  ErrPartialProcessList,
			want: ProcessList{Partial: true, Began: began, At: at},
		},
		{
			name:    "real error",
			procs:   []ComputeProcess{proc},
			err:     realErr,
			want:    ProcessList{},
			wantErr: realErr,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lister := &stubComputeProcessLister{procs: tc.procs, err: tc.err, began: began, at: at}
			ctx, outer := WithResultTime(t.Context())
			got, err := ReadComputeProcesses(ctx, lister)
			if !outer.Began().Equal(tc.want.Began) || !outer.Oldest().Equal(tc.want.At) {
				t.Fatalf("parent span = %v to %v, want %v to %v", outer.Began(), outer.Oldest(), tc.want.Began, tc.want.At)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("result = %#v, want %#v", got, tc.want)
			}
			if lister.calls != 1 {
				t.Fatalf("calls = %d, want 1", lister.calls)
			}
		})
	}
}

func TestParseComputeProcesses(t *testing.T) {
	// Real ppu-smi output from the PPU host (2026-10-10), plus a name with a
	// comma and rows the tool prints when nothing runs.
	out := "135707, sglang::scheduler, 00000000:7E:00.0\n" +
		"1741701, VLLM::StageEngineCoreProc_noid_replica0_DP0, 00000001:C8:00.0\n" +
		"42, python, worker, 00000000:65:00.0\n" +
		"No running processes found\n\n"
	want := []ComputeProcess{
		{PID: 135707, Name: "sglang::scheduler", PCIeBDF: "00000000:7E:00.0"},
		{PID: 1741701, Name: "VLLM::StageEngineCoreProc_noid_replica0_DP0", PCIeBDF: "00000001:C8:00.0"},
		{PID: 42, Name: "python, worker", PCIeBDF: "00000000:65:00.0"},
	}
	if got := parseComputeProcesses(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("parseComputeProcesses = %+v", got)
	}
}

func TestSameBDF(t *testing.T) {
	if !SameBDF("00000000:7E:00.0", "0000:7e:00.0") || SameBDF("0000:7e:00.0", "0000:7f:00.0") || SameBDF("", "") {
		t.Fatal("SameBDF")
	}
}

// OnCard keeps PCI-address matching for cards that have an address and uses
// the explicit device index only for a card the tool cannot address by PCI
// (a UB-attached Ascend chip). Without an index an addressless process
// belongs to no card rather than to every addressless card.
func TestOnCardMatchesByAddressOrExplicitIndex(t *testing.T) {
	for _, tc := range []struct {
		name string
		proc ComputeProcess
		bdf  string
		idx  int
		want bool
	}{
		{"normalized address match", ComputeProcess{PID: 1, PCIeBDF: "00000000:7E:00.0"}, "0000:7e:00.0", 0, true},
		{"address mismatch", ComputeProcess{PID: 1, PCIeBDF: "0000:7f:00.0"}, "0000:7e:00.0", 0, false},
		{"addressless card with explicit matching index", ComputeProcess{PID: 1, CardIndex: 1, HasCardIndex: true}, "", 1, true},
		{"addressless card with explicit other index", ComputeProcess{PID: 1, CardIndex: 0, HasCardIndex: true}, "", 1, false},
		{"addressless card without index", ComputeProcess{PID: 1}, "", 0, false},
		{"index alone does not name a PCI-addressed card", ComputeProcess{PID: 1, CardIndex: 0, HasCardIndex: true}, "0000:7e:00.0", 0, false},
		{"negative card index matches nothing", ComputeProcess{PID: 1, CardIndex: -1, HasCardIndex: true}, "", -1, false},
		{"indexed process on an addressless card with negative index", ComputeProcess{PID: 1, CardIndex: 0, HasCardIndex: true}, "", -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.proc.OnCard(tc.bdf, tc.idx); got != tc.want {
				t.Fatalf("OnCard(%q, %d) = %v, want %v", tc.bdf, tc.idx, got, tc.want)
			}
		})
	}
}

func TestNVIDIAComputeProcessesQueryAndError(t *testing.T) {
	var args []string
	p := &SMIProber{runner: func(_ context.Context, a ...string) (string, error) {
		args = a
		return "7, vllm, 00000000:65:00.0\n", nil
	}}
	procs, err := p.ComputeProcesses(t.Context())
	if err != nil || len(procs) != 1 || procs[0].PID != 7 || !strings.HasPrefix(args[0], "--query-compute-apps=pid,process_name,gpu_bus_id") {
		t.Fatalf("procs = %+v, %v, args %q", procs, err, args)
	}
	p.runner = func(context.Context, ...string) (string, error) { return "", errors.New("nvml unavailable") }
	if _, err := p.ComputeProcesses(t.Context()); err == nil {
		t.Fatal("error swallowed")
	}
}

func TestComputeProcessQueryDoesNotRetryAnUnresponsiveDriver(t *testing.T) {
	calls := 0
	query := func(context.Context, ...string) (string, error) {
		calls++
		return "", ErrCLIUnresponsive
	}
	if _, err := queryComputeProcesses(t.Context(), query, "pci.bus_id", "used_memory"); !errors.Is(err, ErrCLIUnresponsive) || calls != 1 {
		t.Fatalf("query calls = %d, err = %v", calls, err)
	}
}
