package gpu

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
)

func marsReadFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type marsFakeDirEntry struct {
	name string
}

func (e marsFakeDirEntry) Name() string               { return e.name }
func (e marsFakeDirEntry) IsDir() bool                { return false }
func (e marsFakeDirEntry) Type() fs.FileMode          { return fs.ModeCharDevice }
func (e marsFakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

type marsFakeCharInfo struct {
	name string
	rdev uint64
	mode os.FileMode
}

func (i marsFakeCharInfo) Name() string { return i.name }
func (i marsFakeCharInfo) Size() int64  { return 0 }
func (i marsFakeCharInfo) Mode() os.FileMode {
	if i.mode != 0 {
		return i.mode
	}
	return os.ModeDevice | os.ModeCharDevice | 0o660
}
func (i marsFakeCharInfo) ModTime() time.Time { return time.Time{} }
func (i marsFakeCharInfo) IsDir() bool        { return false }
func (i marsFakeCharInfo) Sys() any           { return fakeDeviceStat(i.rdev) }

func marsMakeDev(major, minor uint64) uint64 {
	return ((major & 0xfff) << 8) | ((major & 0xfffff000) << 32) | (minor & 0xff) | ((minor &^ 0xff) << 12)
}

func testMarsProber(t *testing.T) *MarsProber {
	t.Helper()
	listOut := marsReadFixture(t, "ht-smi-x203-list.txt")
	summaryOut := marsReadFixture(t, "ht-smi-x203-summary.txt")
	versionOut := marsReadFixture(t, "ht-smi-x203-version.txt")
	procOut := marsReadFixture(t, "ht-smi-x203-process.txt")
	csvOut := marsReadFixture(t, "ht-smi-x203-csv.txt")

	return &MarsProber{
		hostRoot: t.TempDir(),
		platform: func() accelerator.HostRuntime {
			return accelerator.HostRuntime{OS: "linux", Arch: "arm64"}
		},
		lookPath: func(string) (string, error) { return "/usr/bin/ht-smi", nil },
		run: func(_ context.Context, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			switch {
			case joined == "-L":
				return listOut, nil
			case joined == "-s":
				return summaryOut, nil
			case joined == "--show-version":
				return versionOut, nil
			case joined == "--show-process":
				return procOut, nil
			case strings.HasPrefix(joined, "-o "):
				return "", nil
			default:
				return "", os.ErrInvalid
			}
		},
		readFile: func(path string) ([]byte, error) {
			switch {
			case strings.HasSuffix(path, ".csv"):
				return []byte(csvOut), nil
			case path == "/sys/bus/pci/devices/0001:05:00.0/vendor":
				return []byte("0x2020\n"), nil
			case path == "/sys/bus/pci/devices/0001:05:00.0/drm/renderD132/dev":
				return []byte("226:132\n"), nil
			default:
				return nil, os.ErrNotExist
			}
		},
		readDir: func(path string) ([]os.DirEntry, error) {
			switch path {
			case "/sys/bus/pci/devices/0001:05:00.0/drm":
				return []os.DirEntry{marsFakeDirEntry{"card5"}, marsFakeDirEntry{"renderD132"}}, nil
			case "/dev/dri":
				return []os.DirEntry{marsFakeDirEntry{"card5"}, marsFakeDirEntry{"renderD132"}}, nil
			case "/dev/dri/by-path":
				return []os.DirEntry{marsFakeDirEntry{"pci-0001:05:00.0-render"}}, nil
			default:
				return nil, os.ErrNotExist
			}
		},
		stat: func(path string) (os.FileInfo, error) {
			switch path {
			case "/dev/htcd":
				return marsFakeCharInfo{name: "htcd", rdev: marsMakeDev(240, 0)}, nil
			case "/dev/dri/renderD132":
				return marsFakeCharInfo{name: "renderD132", rdev: marsMakeDev(226, 132)}, nil
			default:
				return nil, os.ErrNotExist
			}
		},
	}
}

func TestMarsProberProbeMetricsProcessesAndRuntimeGate(t *testing.T) {
	p := testMarsProber(t)
	if !p.Available() {
		t.Fatal("MarsProber should be available on X203 fixture")
	}
	gpus, err := p.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if len(gpus) != 1 {
		t.Fatalf("len(gpus) = %d, want 1 (unattached Mars slots omitted)", len(gpus))
	}
	g := gpus[0]
	if g.Vendor != accelerator.VendorMars || g.Name != "X203" || g.PCIeBDF != "0001:05:00.0" || g.DriverVersion != "3.100.0" || g.MemoryTotalBytes != 67108864<<10 {
		t.Fatalf("unexpected GPUInfo: %+v", g)
	}
	fw, ver := p.Framework(context.Background())
	if fw != "hpcc" || ver != "3.8.2.5" {
		t.Fatalf("Framework = (%q, %q), want (hpcc, 3.8.2.5)", fw, ver)
	}

	metrics, err := p.Metrics(context.Background())
	if err != nil || len(metrics) != 1 {
		t.Fatalf("Metrics = (%+v, %v), want 1 sample", metrics, err)
	}
	if metrics[0].Vendor != accelerator.VendorMars || metrics[0].UUID != g.UUID || metrics[0].Values["gpuworks_gpu_memory_used_bytes"] != 27671488*1024 {
		t.Fatalf("unexpected metric: %+v", metrics[0])
	}

	procs, err := p.ComputeProcesses(context.Background())
	if err != nil || len(procs) != 1 || procs[0].PID != 5216 || procs[0].PCIeBDF != "0001:05:00.0" || procs[0].MemoryBytes != 26154<<20 {
		t.Fatalf("ComputeProcesses = (%+v, %v)", procs, err)
	}

	// Workload runtimes are intentionally closed until multi-card verification completes.
	for _, drv := range []string{agentruntime.DriverDocker, agentruntime.DriverUdocker, agentruntime.DriverNerdctl} {
		inj := p.RuntimeInjectionForDriver([]int{0}, agentruntime.Target{Name: drv, View: agentruntime.ViewHost})
		if inj.UnsupportedReason == "" {
			t.Fatalf("expected runtime admission refusal for %s while Mars declares no runtimes", drv)
		}
	}
}

func TestMarsProberFailureAndEdgePaths(t *testing.T) {
	t.Run("timeout or command error with partial output", func(t *testing.T) {
		p := testMarsProber(t)
		listOut := marsReadFixture(t, "ht-smi-x203-list.txt")
		p.run = func(_ context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "-L" {
				return listOut, context.DeadlineExceeded
			}
			return "", context.DeadlineExceeded
		}
		if p.Available() {
			t.Fatal("Available() must be false when ht-smi returns an error")
		}
		if _, err := p.list(context.Background()); err == nil {
			t.Fatal("list() must fail when ht-smi returns an error with partial output")
		}
	})

	t.Run("empty or garbled inventory", func(t *testing.T) {
		for name, out := range map[string]string{
			"empty":     "",
			"truncated": "ht-smi version: 3.100.0\nGPU#0 X203\n",
			"duplicate": "ht-smi version: 3.100.0\nGPU#0 X203 0001:05:00.0 Available (UUID: GPU-a)\nGPU#0 X203 0001:06:00.0 Available (UUID: GPU-b)\n",
		} {
			t.Run(name, func(t *testing.T) {
				p := testMarsProber(t)
				p.run = func(_ context.Context, args ...string) (string, error) {
					if strings.Join(args, " ") == "-L" {
						return out, nil
					}
					return "", nil
				}
				if _, err := p.list(context.Background()); err == nil {
					t.Fatalf("list() accepted %s output", name)
				}
			})
		}
	})

	t.Run("missing summary refuses incomplete capacity", func(t *testing.T) {
		p := testMarsProber(t)
		origRun := p.run
		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "-s" {
				return "", os.ErrDeadlineExceeded
			}
			return origRun(ctx, args...)
		}
		if _, err := p.list(context.Background()); err == nil {
			t.Fatal("list() must fail when ht-smi -s is unavailable")
		}
	})

	t.Run("Metrics refuses baseline drift after probe", func(t *testing.T) {
		p := testMarsProber(t)
		if _, err := p.Probe(context.Background()); err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		origRun := p.run
		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "-L" {
				return "ht-smi version: 3.100.0\nGPU#0 X203 0001:06:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000999)\n", nil
			}
			return origRun(ctx, args...)
		}
		if _, err := p.Metrics(context.Background()); err == nil || !strings.Contains(err.Error(), "changed since probe") {
			t.Fatalf("expected baseline drift error, got %v", err)
		}
	})

	t.Run("ComputeProcesses handles idle card, incomplete table, mid-query drift, and unmapped index", func(t *testing.T) {
		idleOut := strings.Join([]string{
			"+--------------------------------------------------------------------------------+",
			"| Process:                                                                       |",
			"|  GPU                 PID            Process Name                 GPU Memory    |",
			"|                                                                  Usage(MiB)    |",
			"|================================================================================|",
			"|  no process found                                                              |",
			"+--------------------------------------------------------------------------------+",
			"End of Log",
		}, "\n") + "\n"

		p := testMarsProber(t)
		if _, err := p.Probe(context.Background()); err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		origRun := p.run
		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "--show-process" {
				return idleOut, nil
			}
			return origRun(ctx, args...)
		}
		procs, err := p.ComputeProcesses(context.Background())
		if err != nil || len(procs) != 0 {
			t.Fatalf("idle ComputeProcesses = (%+v, %v), want empty nil error", procs, err)
		}

		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "--show-process" {
				return "| Process: |\n| GPU PID Process Name GPU Memory |\n", nil
			}
			return origRun(ctx, args...)
		}
		if _, err := p.ComputeProcesses(context.Background()); err == nil || !strings.Contains(err.Error(), "Mars process table") {
			t.Fatalf("expected Mars process table error, got %v", err)
		}

		malformed := strings.Join([]string{
			"| Process: |",
			"| GPU PID Process Name GPU Memory |",
			"| badrow |",
			"+--------+",
			"End of Log",
		}, "\n") + "\n"
		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "--show-process" {
				return malformed, nil
			}
			return origRun(ctx, args...)
		}
		if _, err := p.ComputeProcesses(context.Background()); err == nil || strings.Contains(err.Error(), "MetaX") || !strings.Contains(err.Error(), "Mars") {
			t.Fatalf("expected Mars-labeled error without MetaX leak, got %v", err)
		}

		unmapped := strings.Replace(marsReadFixture(t, "ht-smi-x203-process.txt"), "|  0 ", "|  7 ", 1)
		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "--show-process" {
				return unmapped, nil
			}
			return origRun(ctx, args...)
		}
		if _, err := p.ComputeProcesses(context.Background()); err == nil || !strings.Contains(err.Error(), "unmapped device index 7") {
			t.Fatalf("expected unmapped index error, got %v", err)
		}

		listCalls := 0
		p.run = func(ctx context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "-L" {
				listCalls++
				if listCalls == 2 {
					return "ht-smi version: 3.100.0\nGPU#0 X203 0001:06:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000999)\n", nil
				}
			}
			return origRun(ctx, args...)
		}
		if _, err := p.ComputeProcesses(context.Background()); err == nil || !strings.Contains(err.Error(), "changed during process query") {
			t.Fatalf("expected mid-query inventory change error, got %v", err)
		}
	})

	t.Run("Probe falls back to PCI roster when ht-smi is missing", func(t *testing.T) {
		root := t.TempDir()
		devDir := filepath.Join(root, "sys", "bus", "pci", "devices", "0001:05:00.0")
		if err := os.MkdirAll(devDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, val := range map[string]string{
			"vendor": "0x2020\n",
			"device": "0x7800\n",
			"class":  "0x038000\n",
		} {
			if err := os.WriteFile(filepath.Join(devDir, name), []byte(val), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		driverDir := filepath.Join(root, "sys", "bus", "pci", "drivers", "MARS")
		if err := os.MkdirAll(driverDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(driverDir, filepath.Join(devDir, "driver")); err != nil {
			t.Fatal(err)
		}

		p := &MarsProber{
			hostRoot: root,
			lookPath: func(string) (string, error) { return "", os.ErrNotExist },
		}
		gpus, err := p.Probe(context.Background())
		if err != nil {
			t.Fatalf("PCI roster fallback Probe failed: %v", err)
		}
		if len(gpus) != 1 || gpus[0].Vendor != accelerator.VendorMars || gpus[0].Name != "X203" || gpus[0].PCIeBDF != "0001:05:00.0" {
			t.Fatalf("unexpected PCI roster fallback GPUInfo: %+v", gpus)
		}
	})
}
