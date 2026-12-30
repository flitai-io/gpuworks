package gpu

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
}

func (i marsFakeCharInfo) Name() string       { return i.name }
func (i marsFakeCharInfo) Size() int64        { return 0 }
func (i marsFakeCharInfo) Mode() os.FileMode  { return os.ModeDevice | os.ModeCharDevice | 0o660 }
func (i marsFakeCharInfo) ModTime() time.Time { return time.Time{} }
func (i marsFakeCharInfo) IsDir() bool        { return false }
func (i marsFakeCharInfo) Sys() any           { return &syscall.Stat_t{Rdev: i.rdev} }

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
				return []os.DirEntry{marsFakeDirEntry{"renderD132"}}, nil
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

func TestMarsProberProbeMetricsProcessesAndGrant(t *testing.T) {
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

	inj := p.RuntimeInjectionForDriver([]int{0}, agentruntime.Target{Name: agentruntime.DriverUdocker, View: agentruntime.ViewHost})
	if inj.UnsupportedReason != "" {
		t.Fatalf("unexpected refusal: %s", inj.UnsupportedReason)
	}
	if inj.Env["HPCC_VISIBLE_DEVICES"] != "0" || inj.Env["CUDA_VISIBLE_DEVICES"] != "0" {
		t.Fatalf("unexpected env: %+v", inj.Env)
	}
	if len(inj.Grant.Devices) != 2 || inj.Grant.Devices[0].Path != "/dev/htcd" || inj.Grant.Devices[1].Path != "/dev/dri/renderD132" {
		t.Fatalf("unexpected granted devices: %+v", inj.Grant.Devices)
	}

	// Refuse drift after probe baseline changes.
	p.run = func(_ context.Context, args ...string) (string, error) {
		if strings.Join(args, " ") == "-L" {
			return "ht-smi version: 3.100.0\nGPU#0 X203 0001:06:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000999)\n", nil
		}
		return "", os.ErrInvalid
	}
	drifted := p.RuntimeInjectionForDriver([]int{0}, agentruntime.Target{Name: agentruntime.DriverUdocker, View: agentruntime.ViewHost})
	if !strings.Contains(drifted.UnsupportedReason, "changed") {
		t.Fatalf("expected drift refusal, got %+v", drifted)
	}
}

func TestMarsProberFailurePaths(t *testing.T) {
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

	t.Run("unsupported runtime and missing control device refuse grant", func(t *testing.T) {
		p := testMarsProber(t)
		if _, err := p.Probe(context.Background()); err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		// Docker is not in Mars verified runtimes.
		dockerInj := p.RuntimeInjectionForDriver([]int{0}, agentruntime.Target{Name: agentruntime.DriverDocker, View: agentruntime.ViewGranted})
		if dockerInj.UnsupportedReason == "" {
			t.Fatal("expected docker runtime refusal for Mars")
		}
		// Missing /dev/htcd refuses udocker grant.
		origStat := p.stat
		p.stat = func(path string) (os.FileInfo, error) {
			if path == "/dev/htcd" {
				return nil, os.ErrNotExist
			}
			return origStat(path)
		}
		missingCtrl := p.RuntimeInjectionForDriver([]int{0}, agentruntime.Target{Name: agentruntime.DriverUdocker, View: agentruntime.ViewHost})
		if !strings.Contains(missingCtrl.UnsupportedReason, "/dev/htcd") {
			t.Fatalf("expected /dev/htcd refusal, got %+v", missingCtrl)
		}
	})
}
