package gpu

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/pkg/topoparse"
)

func readIluvatarFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Recorded on this host on 2026-12-07 (ixsmi 5.0.0): sixteen MR-V100 cards.
func TestParseIluvatarInfoReadsTheRecordedInventory(t *testing.T) {
	gpus, err := parseIluvatarInfo(readIluvatarFixture(t, "iluvatar-query-gpu-info.csv"))
	if err != nil || len(gpus) != 16 {
		t.Fatalf("parseIluvatarInfo() = %d cards, %v; want 16", len(gpus), err)
	}
	first := gpus[0]
	if first.Index != 0 || first.UUID != "GPU-6dafae55-b361-5d63-8c98-5a9eab85580b" || first.PCIeBDF != "0000:1b:00.0" {
		t.Fatalf("card 0 identity = %+v", first)
	}
	if first.Name != "MR-V100" || first.ArchID != "MR-V100" || first.Vendor != accelerator.VendorIluvatar {
		t.Fatalf("card 0 name = %q, arch = %q, vendor = %q", first.Name, first.ArchID, first.Vendor)
	}
	if first.MemoryTotalBytes != 32768*1024*1024 || first.PowerLimitWatts != 150 || first.DriverVersion != "5.0.0" {
		t.Fatalf("card 0 facts = %+v", first)
	}
	if !first.Healthy || first.HealthStatus != accelerator.HealthOK {
		t.Fatalf("a card with no errors = %+v", first)
	}
}

func TestParseIluvatarInfoRefusesAnIncompleteListing(t *testing.T) {
	good := readIluvatarFixture(t, "iluvatar-query-gpu-info.csv")
	lines := strings.Split(strings.TrimRight(good, "\n"), "\n")
	cases := map[string]string{
		"a truncated row":          strings.Join(lines[:1], "\n") + "\n1, Iluvatar MR-V100\n",
		"a repeated index":         strings.Join([]string{lines[0], strings.Replace(lines[1], "\n", "", 1)}, "\n") + "\n" + strings.Replace(lines[1], "1,", "0,", 1),
		"a repeated PCI address":   lines[0] + "\n" + strings.Replace(lines[1], "00000000:1C:00.0", "00000000:1B:00.0", 1),
		"a non-numeric index":      strings.Replace(lines[0], "0, Iluvatar", "x, Iluvatar", 1),
		"negative index":           strings.Replace(lines[0], "0, Iluvatar", "-1, Iluvatar", 1),
		"missing UUID":             strings.Replace(lines[0], strings.Split(lines[0], ",")[2], "", 1),
		"missing name":             strings.Replace(lines[0], "Iluvatar MR-V100", "", 1),
		"invalid total memory":     strings.Replace(lines[0], "32768", "N/A", 1),
		"overflowing total memory": strings.Replace(lines[0], "32768", "8796093022208", 1),
		"a malformed PCI address":  strings.Replace(lines[0], "00000000:1B:00.0", "00000000:1B:00.8", 1),
	}
	for name, out := range cases {
		if gpus, err := parseIluvatarInfo(out); err == nil {
			t.Errorf("%s: parsed %d cards, want a refused listing", name, len(gpus))
		}
	}
}

func TestParseIluvatarInfoFlagsUncorrectedMemoryErrors(t *testing.T) {
	row := "3, Iluvatar MR-V100, GPU-12b46904-de51-5d6c-83ac-7de06e5c2e1b, 00000000:20:00.0, 32768, 150, 5.0.0, 2, 0"
	gpus, err := parseIluvatarInfo(row)
	if err != nil || len(gpus) != 1 {
		t.Fatalf("parseIluvatarInfo() = %+v, %v", gpus, err)
	}
	if gpus[0].HealthCode != accelerator.HealthMemoryUncorrectable || gpus[0].Healthy {
		t.Fatalf("a card with volatile uncorrected errors = %+v", gpus[0])
	}
	history := strings.Replace(row, ", 2, 0", ", 0, 4", 1)
	gpus, err = parseIluvatarInfo(history)
	if err != nil || len(gpus) != 1 {
		t.Fatalf("parseIluvatarInfo(history) = %+v, %v", gpus, err)
	}
	if gpus[0].HealthCode != accelerator.HealthMemoryErrorHistory || !gpus[0].Healthy {
		t.Fatalf("a card with lifetime errors only = %+v", gpus[0])
	}
}

func TestParseIluvatarMetricsReadsMemoryInBytes(t *testing.T) {
	metrics, err := parseIluvatarMetrics(readIluvatarFixture(t, "iluvatar-query-gpu-metrics.csv"))
	if err != nil || len(metrics) != 16 {
		t.Fatalf("parseIluvatarMetrics() = %d rows, %v; want 16", len(metrics), err)
	}
	m := metrics[0]
	if m.Index != 0 || m.Vendor != accelerator.VendorIluvatar {
		t.Fatalf("metric 0 = %+v", m)
	}
	if m.Values["gpuworks_gpu_memory_total_bytes"] != 32768*1024*1024 {
		t.Fatalf("total memory = %v", m.Values["gpuworks_gpu_memory_total_bytes"])
	}
	if m.Values["gpuworks_gpu_memory_used_bytes"] != 30826*1024*1024 {
		t.Fatalf("used memory = %v", m.Values["gpuworks_gpu_memory_used_bytes"])
	}
}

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

// After one empty observation, a slow driver can serve that very answer
// again. It must not count towards releasing the card a second time.
func TestIluvatarCannotReleaseACardOnRepeatedCachedAnswers(t *testing.T) {
	queryTimings(t, 3*time.Second, 5*time.Second, time.Minute)
	flag := filepath.Join(t.TempDir(), "slow")
	t.Setenv("IXSMI_SLOW", flag)
	useIxsmiCase(t, `#!/bin/sh
if [ -e "$IXSMI_SLOW" ]; then
  /bin/rm "$IXSMI_SLOW"
  /bin/sleep 0.65
  echo "77, vllm, 00000000:36:00.0, 3138"
fi
`)
	p := &IluvatarProber{}
	if procs, err := p.ComputeProcesses(t.Context()); err != nil || len(procs) != 0 {
		t.Fatalf("initial empty observation: %v %v", procs, err)
	}
	if err := os.WriteFile(flag, nil, 0600); err != nil {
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
	if procs, err := p.ComputeProcesses(t.Context()); err != nil || len(procs) != 1 || procs[0].PID != 77 {
		t.Fatalf("lost the new delayed reading: %v %v", procs, err)
	}
	if next, err := p.ComputeProcesses(t.Context()); err != nil || len(next) != 0 {
		t.Fatalf("reused a delayed reading: %v %v", next, err)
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
	procs, err := p.ComputeProcesses(t.Context())
	if err != nil || len(procs) != 1 || procs[0].PID != 7 {
		t.Fatalf("query after releasing the driver: %v, %v", procs, err)
	}
}

func TestIluvatarOnlyAcceptsAFreshListingFromOnePoll(t *testing.T) {
	ready := make(chan iluvatarProcessSample, 1)
	ready <- iluvatarProcessSample{at: time.Now().Add(-2 * vendorQueryMaxAge)}
	p := &IluvatarProber{pendingProcesses: ready}
	ctx, span := WithResultTime(t.Context())
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.ComputeProcesses(cancelled); err != context.Canceled {
		t.Fatalf("cancelled poll: %v", err)
	}
	p.processMu.Lock()
	_, err := p.ComputeProcesses(ctx)
	p.processMu.Unlock()
	if !IsCLIUnresponsive(err) || len(ready) != 1 {
		t.Fatal("a competing poll consumed the listing")
	}
	if _, err := p.ComputeProcesses(ctx); !IsCLIUnresponsive(err) || !span.Oldest().IsZero() {
		t.Fatal("counted an expired empty listing as a new observation")
	}
	if p.pendingProcesses != nil {
		t.Fatal("expired listing blocks the next poll")
	}
}

func TestIluvatarComputeProcessesReportsACLIFailure(t *testing.T) {
	useIxsmiCase(t, "#!/bin/sh\necho 7, python, 0000:3d:00.0, 1\nexit 3\n")
	if procs, err := (&IluvatarProber{}).ComputeProcesses(t.Context()); err == nil || procs != nil {
		t.Fatalf("ComputeProcesses() = %+v, %v; want the CLI failure", procs, err)
	}
}

func TestIluvatarTopologyReadsTheRecordedMatrix(t *testing.T) {
	t.Setenv("IXSMI_FIXTURE", filepath.Join(wd(t), "testdata", "iluvatar-topo-m.txt"))
	useIxsmiCase(t, `#!/bin/sh
[ "$*" = 'topo -m' ] || exit 2
exec /bin/cat "$IXSMI_FIXTURE"
`)
	matrix, err := topoparse.ParseAuto((&IluvatarProber{}).Topology(t.Context()))
	if err != nil || len(matrix.GPUs) != 4 || len(matrix.NUMAGroups[3]) != 4 || matrix.Matrix[0][1].Raw != "PXB" || matrix.GPUs[0].CPUAffinity != "24-31,88-95" {
		t.Fatalf("recorded topology = %+v, %v", matrix, err)
	}
}

func TestIluvatarTopologyIsEmptyWhenTheCLIFails(t *testing.T) {
	useIxsmiCase(t, "#!/bin/sh\necho partial\nexit 2\n")
	if got := (&IluvatarProber{}).Topology(t.Context()); got != "" {
		t.Fatalf("Topology() = %q, want empty", got)
	}
}

func TestIluvatarDriverVersionIgnoresDiagnostics(t *testing.T) {
	useIxsmiCase(t, "#!/bin/sh\necho diagnostic >&2\necho 5.0.0\n")
	ctx, span := WithResultTime(t.Context())
	if got := (&IluvatarProber{}).DriverVersion(ctx); got != "5.0.0" {
		t.Fatalf("DriverVersion() = %q", got)
	}
	if span.Began().IsZero() || span.Oldest().Before(span.Began()) {
		t.Fatal("lost the query duration")
	}
}

func TestIluvatarFindsTheHostSDKWithoutAShellProfile(t *testing.T) {
	withHostRoot(t, "/usr/local/corex/bin/ixsmi", "/usr/bin/env")
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("LD_LIBRARY_PATH", "/agent-only")
	const script = `#!/bin/sh
[ "$*" = '-t 1 -m -- /usr/bin/env LD_LIBRARY_PATH=/usr/local/corex/lib64:/usr/local/corex/lib /usr/local/corex/bin/ixsmi --query-gpu=driver_version --format=csv,noheader,nounits' ] || exit 2
echo 5.0.0
`
	if err := os.WriteFile(filepath.Join(dir, "nsenter"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if got := (&IluvatarProber{}).DriverVersion(t.Context()); got != "5.0.0" {
		t.Fatalf("version from host SDK = %q", got)
	}
	if os.Getenv("LD_LIBRARY_PATH") != "/agent-only" {
		t.Fatal("agent library path changed")
	}
}

// Probe runs ixsmi through the PATH it finds it on: the same path the
// agent uses on a host, so this exercises the real listing and the baseline.
func TestIluvatarProbePublishesTheIdentitiesAGrantIsCheckedAgainst(t *testing.T) {
	useIxsmi(t)

	p := &IluvatarProber{hostRoot: t.TempDir()}
	gpus, err := p.Probe(context.Background())
	if err != nil || len(gpus) != 16 || gpus[1].UUID != "GPU-e3ae6845-d569-5ee2-9c14-fe839a169248" {
		t.Fatalf("Probe() = %d cards, %v", len(gpus), err)
	}
	if got := p.seen.all(); len(got) != 16 {
		t.Fatalf("baseline holds %d cards, want 16", len(got))
	}
}

// fakeIluvatarHost describes the host a grant is checked against: the cards
// ixsmi lists are the fixture's sixteen, each node is a character device whose
// major:minor matches the driver's sysfs mapping, and the runtime control node
// and host driver libraries are present.
type fakeIluvatarHost struct {
	t                *testing.T
	sysfs            map[string]string
	devices          map[string]os.FileInfo
	missingLibraries map[string]bool
}

type fakeDevice struct {
	mode os.FileMode
	rdev uint64
}

func (f fakeDevice) Name() string       { return "" }
func (f fakeDevice) Size() int64        { return 0 }
func (f fakeDevice) Mode() os.FileMode  { return f.mode }
func (f fakeDevice) ModTime() time.Time { return time.Time{} }
func (f fakeDevice) IsDir() bool        { return false }
func (f fakeDevice) Sys() any           { return &syscall.Stat_t{Rdev: f.rdev} }

func newFakeIluvatarHost(t *testing.T) *fakeIluvatarHost {
	h := &fakeIluvatarHost{t: t, sysfs: map[string]string{}, devices: map[string]os.FileInfo{}, missingLibraries: map[string]bool{}}
	for i := 0; i < 16; i++ {
		h.sysfs["/sys/class/iluvatar-sys/iluvatar"+strconv.Itoa(i)+"/dev"] = "234:" + strconv.Itoa(i) + "\n"
		h.devices["/dev/iluvatar"+strconv.Itoa(i)] = fakeDevice{mode: os.ModeDevice | os.ModeCharDevice, rdev: 234<<8 | uint64(i)}
	}
	h.devices["/dev/itrctl"] = fakeDevice{mode: os.ModeDevice | os.ModeCharDevice, rdev: 511 << 8}
	return h
}

func (h *fakeIluvatarHost) prober() *IluvatarProber {
	return &IluvatarProber{
		hostRoot: h.t.TempDir(),
		readFile: func(path string) ([]byte, error) {
			if raw, ok := h.sysfs[path]; ok {
				return []byte(raw), nil
			}
			return nil, os.ErrNotExist
		},
		stat: func(path string) (os.FileInfo, error) {
			for _, library := range iluvatarDriverLibraries {
				if path != library {
					continue
				}
				if h.missingLibraries[library] {
					return nil, os.ErrNotExist
				}
				return fakeDevice{mode: 0}, nil
			}
			if info, ok := h.devices[path]; ok {
				return info, nil
			}
			return nil, os.ErrNotExist
		},
	}
}

// useIxsmi points PATH at an ixsmi that lists the fixture cards, the way the
// probe sees them.
func useIxsmi(t *testing.T) {
	t.Helper()
	useIxsmiListing(t, filepath.Join(wd(t), "testdata", "iluvatar-query-gpu-info.csv"))
}

// useIxsmiListing points PATH at an ixsmi that lists the given file, so a test
// can change what the driver reports between probe and grant.
func useIxsmiListing(t *testing.T, listing string) {
	t.Helper()
	t.Setenv("IXSMI_FIXTURE", listing)
	script := `#!/bin/sh
case "$1" in
--query-gpu=index,name,uuid*) exec /bin/cat "$IXSMI_FIXTURE" ;;
*) exit 2 ;;
esac
`
	useIxsmiCase(t, script)
}

// useIxsmiCase points PATH at a script that answers only the ixsmi queries it
// names, so the test sees exactly what the prober ran.
func useIxsmiCase(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ixsmi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// A grant names the selected cards' nodes, the runtime control node and the
// host driver libraries, and exposes the selection through CUDA_VISIBLE_DEVICES.
// Docker sees only the granted nodes, so the selection names their positions.
func TestIluvatarGrantsSelectedCardsWithTheRuntimeDevices(t *testing.T) {
	useIxsmi(t)
	h := newFakeIluvatarHost(t)
	inj := h.prober().RuntimeInjectionForDriver([]int{0, 3}, agentruntime.TargetNamed(accelerator.RuntimeDocker))
	if inj.UnsupportedReason != "" {
		t.Fatalf("RuntimeInjection refused: %s", inj.UnsupportedReason)
	}
	want := []agentruntime.Device{
		{Path: "/dev/iluvatar0", Access: agentruntime.DeviceAccessAll},
		{Path: "/dev/iluvatar3", Access: agentruntime.DeviceAccessAll},
		{Path: "/dev/itrctl", Access: agentruntime.DeviceAccessAll},
	}
	if len(inj.Grant.Devices) != len(want) {
		t.Fatalf("Devices = %+v, want %+v", inj.Grant.Devices, want)
	}
	for i := range want {
		if inj.Grant.Devices[i] != want[i] {
			t.Fatalf("Devices[%d] = %+v, want %+v", i, inj.Grant.Devices[i], want[i])
		}
	}
	if inj.Grant.RuntimeClass != agentruntime.PlainRuntimeClass {
		t.Fatalf("RuntimeClass = %q, want the plain runtime", inj.Grant.RuntimeClass)
	}
	if inj.Env[accelerator.EnvCUDAVisibleDevices] != "0,1" {
		t.Fatalf("CUDA_VISIBLE_DEVICES = %q, want container numbers 0,1", inj.Env[accelerator.EnvCUDAVisibleDevices])
	}
	if len(inj.Mounts) != len(iluvatarDriverLibraries) {
		t.Fatalf("Mounts = %+v, want %d host libraries", inj.Mounts, len(iluvatarDriverLibraries))
	}
	for i, library := range iluvatarDriverLibraries {
		if got := inj.Mounts[i]; got.Source != library || got.Target != library || !got.ReadOnly {
			t.Fatalf("Mounts[%d] = %+v, want %s read-only at its own path", i, got, library)
		}
	}
	if len(inj.Grant.Replaces.Devices) != 17 {
		t.Fatalf("Replaces.Devices = %d entries, want the sixteen cards and the control node", len(inj.Grant.Replaces.Devices))
	}
}

// Docker passes only the selected nodes, so Corex numbers them in host order
// from zero; the selection must name those container numbers.
func TestIluvatarDockerNamesCompactIndexes(t *testing.T) {
	useIxsmi(t)
	h := newFakeIluvatarHost(t)
	p := h.prober()
	inj := p.RuntimeInjectionForDriver([]int{4, 5, 6, 7}, agentruntime.TargetNamed(accelerator.RuntimeDocker))
	if inj.UnsupportedReason != "" {
		t.Fatalf("docker: refused: %s", inj.UnsupportedReason)
	}
	if got := inj.Env[accelerator.EnvCUDAVisibleDevices]; got != "0,1,2,3" {
		t.Fatalf("docker: CUDA_VISIBLE_DEVICES = %q, want 0,1,2,3", got)
	}
}

// Every shortfall refuses the whole grant: the container must not start with
// some of its cards.
func TestIluvatarRefusesAnUnverifiableGrant(t *testing.T) {
	useIxsmi(t)
	cases := map[string]func(h *fakeIluvatarHost, p *IluvatarProber) []int{
		"an index the host does not list": func(*fakeIluvatarHost, *IluvatarProber) []int { return []int{16} },
		"an index selected twice":         func(*fakeIluvatarHost, *IluvatarProber) []int { return []int{1, 1} },
		"a card whose node is missing": func(h *fakeIluvatarHost, _ *IluvatarProber) []int {
			delete(h.devices, "/dev/iluvatar2")
			return []int{2}
		},
		"a node whose minor the driver disagrees with": func(h *fakeIluvatarHost, _ *IluvatarProber) []int {
			h.sysfs["/sys/class/iluvatar-sys/iluvatar2/dev"] = "234:9\n"
			return []int{2}
		},
		"no runtime control node": func(h *fakeIluvatarHost, _ *IluvatarProber) []int {
			delete(h.devices, "/dev/itrctl")
			return []int{0}
		},
		"no host libcuda": func(h *fakeIluvatarHost, _ *IluvatarProber) []int {
			h.missingLibraries[iluvatarDriverLibrary] = true
			return []int{0}
		},
		"no host libixml": func(h *fakeIluvatarHost, _ *IluvatarProber) []int {
			h.missingLibraries[iluvatarPlatformLibrary] = true
			return []int{0}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			h := newFakeIluvatarHost(t)
			p := h.prober()
			indexes := setup(h, p)
			inj := p.RuntimeInjectionForDriver(indexes, agentruntime.TargetNamed(accelerator.RuntimeDocker))
			if inj.UnsupportedReason == "" {
				t.Fatalf("RuntimeInjection granted %v: %+v", indexes, inj)
			}
			if len(inj.Grant.Devices) != 0 || len(inj.Env) != 0 || len(inj.Mounts) != 0 {
				t.Fatalf("a refused grant still carried a device, env or mount: %+v", inj)
			}
		})
	}
}

// A card that was replaced after probe is a different card, even at the same
// index: the grant names only what the probe saw.
func TestIluvatarRefusesACardThatChangedSinceProbe(t *testing.T) {
	listing := filepath.Join(t.TempDir(), "ixsmi.csv")
	raw := readIluvatarFixture(t, "iluvatar-query-gpu-info.csv")
	if err := os.WriteFile(listing, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	useIxsmiListing(t, listing)

	h := newFakeIluvatarHost(t)
	p := h.prober()
	if _, err := p.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	swapped := strings.Replace(raw,
		"GPU-6dafae55-b361-5d63-8c98-5a9eab85580b, 00000000:1B:00.0",
		"GPU-00000000-0000-5000-8000-000000000000, 00000000:21:00.0", 1)
	if swapped == raw {
		t.Fatal("fixture card 0 not found")
	}
	if err := os.WriteFile(listing, []byte(swapped), 0o644); err != nil {
		t.Fatal(err)
	}

	inj := p.RuntimeInjectionForDriver([]int{0}, agentruntime.TargetNamed(accelerator.RuntimeDocker))
	if inj.UnsupportedReason == "" || len(inj.Grant.Devices) != 0 {
		t.Fatalf("a card that changed since probe was granted: %+v", inj)
	}
	if inj := p.RuntimeInjectionForDriver([]int{1}, agentruntime.TargetNamed(accelerator.RuntimeDocker)); inj.UnsupportedReason != "" {
		t.Fatalf("an unchanged card was refused: %s", inj.UnsupportedReason)
	}
}

// A runtime Iluvatar cards are not declared for gets nothing, whatever it asks.
func TestIluvatarRefusesARuntimeItDoesNotDeclare(t *testing.T) {
	useIxsmi(t)
	for _, name := range []string{accelerator.RuntimeNerdctl, accelerator.RuntimeKube, "udocker"} {
		h := newFakeIluvatarHost(t)
		inj := h.prober().RuntimeInjectionForDriver([]int{0}, agentruntime.TargetNamed(name))
		if inj.UnsupportedReason == "" || len(inj.Grant.Devices) != 0 {
			t.Fatalf("%s was granted Iluvatar cards: %+v", name, inj)
		}
	}
}

func TestIluvatarRuntimeInjectionOfNothingGrantsNothing(t *testing.T) {
	p := &IluvatarProber{}
	if inj := p.RuntimeInjection(nil); inj.UnsupportedReason != "" || len(inj.Env) != 0 || len(inj.Mounts) != 0 {
		t.Fatalf("RuntimeInjection(nil) = %+v, want an empty grant", inj)
	}
}

func wd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
