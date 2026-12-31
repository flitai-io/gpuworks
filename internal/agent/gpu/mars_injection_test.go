package gpu

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
)

func testMultiCardMarsProber(t *testing.T) *MarsProber {
	t.Helper()
	listOut := strings.Join([]string{
		"ht-smi version: 3.100.0",
		"GPU#0 X203 0001:05:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000200)",
		"GPU#1 X203 0001:06:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000201)",
		"GPU#2 X203 0001:07:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000202)",
		"GPU#3 X203 0001:08:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000203)",
	}, "\n") + "\n"
	summaryOut := strings.Join([]string{
		"GPU#0 X203 0001:05:00.0",
		"  vram total : 67108864 KB",
		"GPU#1 X203 0001:06:00.0",
		"  vram total : 67108864 KB",
		"GPU#2 X203 0001:07:00.0",
		"  vram total : 67108864 KB",
		"GPU#3 X203 0001:08:00.0",
		"  vram total : 67108864 KB",
	}, "\n") + "\n"
	versionOut := marsReadFixture(t, "ht-smi-x203-version.txt")

	type cardSpec struct {
		bdf    string
		card   string
		render string
		minor  uint64
	}
	cards := []cardSpec{
		{"0001:05:00.0", "card1", "renderD129", 129},
		{"0001:06:00.0", "card2", "renderD130", 130},
		{"0001:07:00.0", "card3", "renderD131", 131},
		{"0001:08:00.0", "card4", "renderD132", 132},
	}

	return &MarsProber{
		hostRoot: t.TempDir(),
		platform: func() accelerator.HostRuntime {
			return accelerator.HostRuntime{OS: "linux", Arch: "arm64"}
		},
		lookPath: func(string) (string, error) { return "/usr/bin/ht-smi", nil },
		run: func(_ context.Context, args ...string) (string, error) {
			switch strings.Join(args, " ") {
			case "-L":
				return listOut, nil
			case "-s":
				return summaryOut, nil
			case "--show-version":
				return versionOut, nil
			default:
				return "", os.ErrInvalid
			}
		},
		readFile: func(path string) ([]byte, error) {
			for _, c := range cards {
				if path == "/sys/bus/pci/devices/"+c.bdf+"/vendor" {
					return []byte("0x2020\n"), nil
				}
				if path == "/sys/bus/pci/devices/"+c.bdf+"/drm/"+c.render+"/dev" {
					return []byte("226:" + strings.TrimPrefix(c.render, "renderD") + "\n"), nil
				}
			}
			return nil, os.ErrNotExist
		},
		readDir: func(path string) ([]os.DirEntry, error) {
			for _, c := range cards {
				if path == "/sys/bus/pci/devices/"+c.bdf+"/drm" {
					return []os.DirEntry{marsFakeDirEntry{c.card}, marsFakeDirEntry{c.render}}, nil
				}
			}
			if path == "/dev/dri" {
				return []os.DirEntry{
					marsFakeDirEntry{"card1"}, marsFakeDirEntry{"renderD129"},
					marsFakeDirEntry{"card2"}, marsFakeDirEntry{"renderD130"},
					marsFakeDirEntry{"card3"}, marsFakeDirEntry{"renderD131"},
					marsFakeDirEntry{"card4"}, marsFakeDirEntry{"renderD132"},
				}, nil
			}
			if path == "/dev/dri/by-path" {
				return []os.DirEntry{
					marsFakeDirEntry{"pci-0001:05:00.0-render"},
					marsFakeDirEntry{"pci-0001:06:00.0-render"},
					marsFakeDirEntry{"pci-0001:07:00.0-render"},
					marsFakeDirEntry{"pci-0001:08:00.0-render"},
				}, nil
			}
			return nil, os.ErrNotExist
		},
		stat: func(path string) (os.FileInfo, error) {
			if path == "/dev/htcd" {
				return marsFakeCharInfo{name: "htcd", rdev: marsMakeDev(240, 0)}, nil
			}
			for _, c := range cards {
				if path == "/dev/dri/"+c.render {
					return marsFakeCharInfo{name: c.render, rdev: marsMakeDev(226, c.minor)}, nil
				}
			}
			return nil, os.ErrNotExist
		},
	}
}

func TestMarsGrantMultiCardViewsAndByPathStripping(t *testing.T) {
	p := testMultiCardMarsProber(t)
	if _, err := p.Probe(context.Background()); err != nil {
		t.Fatalf("Probe failed: %v", err)
	}

	hostInj := p.marsGrantForIndexes([]int{1, 3}, agentruntime.ViewHost)
	if hostInj.UnsupportedReason != "" {
		t.Fatalf("ViewHost grant refused: %s", hostInj.UnsupportedReason)
	}
	if hostInj.Env["HPCC_VISIBLE_DEVICES"] != "1,3" || hostInj.Env["CUDA_VISIBLE_DEVICES"] != "1,3" {
		t.Fatalf("ViewHost env = %+v, want 1,3", hostInj.Env)
	}
	if len(hostInj.Grant.Devices) != 3 || hostInj.Grant.Devices[0].Path != "/dev/htcd" ||
		hostInj.Grant.Devices[1].Path != "/dev/dri/renderD130" || hostInj.Grant.Devices[2].Path != "/dev/dri/renderD132" {
		t.Fatalf("unexpected granted devices: %+v", hostInj.Grant.Devices)
	}
	for _, mustStrip := range []string{
		"/dev/htcd",
		"/dev/dri",
		"/dev/dri/by-path",
		"/dev/dri/by-path/pci-0001:05:00.0-render",
		"/dev/dri/by-path/pci-0001:07:00.0-render",
		"/dev/dri/renderD129",
		"/dev/dri/renderD131",
	} {
		if !slices.Contains(hostInj.Grant.Replaces.Devices, mustStrip) {
			t.Fatalf("Replaces.Devices missing %q: %v", mustStrip, hostInj.Grant.Replaces.Devices)
		}
	}
	stripped := (agentruntime.WorkloadSpec{
		Grant: hostInj.Grant,
		DockerArgs: []string{
			"--device", "/dev/dri/by-path/pci-0001:05:00.0-render",
			"--device", "/dev/dri/renderD129",
			"--ipc=host",
		},
	}).OwnDockerArgs()
	for _, arg := range stripped {
		if strings.Contains(arg, "0001:05:00.0") || strings.Contains(arg, "renderD129") {
			t.Fatalf("unselected by-path/render device leaked through OwnDockerArgs: %v", stripped)
		}
	}

	grantedInj := p.marsGrantForIndexes([]int{1, 3}, agentruntime.ViewGranted)
	if grantedInj.UnsupportedReason != "" {
		t.Fatalf("ViewGranted grant refused: %s", grantedInj.UnsupportedReason)
	}
	if grantedInj.Env["HPCC_VISIBLE_DEVICES"] != "0,1" || grantedInj.Env["CUDA_VISIBLE_DEVICES"] != "0,1" {
		t.Fatalf("ViewGranted env = %+v, want 0,1", grantedInj.Env)
	}

	origReadDir := p.readDir
	p.readDir = func(path string) ([]os.DirEntry, error) {
		if path == "/dev/dri" || path == "/dev/dri/by-path" {
			return nil, os.ErrPermission
		}
		return origReadDir(path)
	}
	fallbackInj := p.marsGrantForIndexes([]int{1}, agentruntime.ViewHost)
	if fallbackInj.UnsupportedReason != "" {
		t.Fatalf("expected grant to succeed when /dev/dri listing fails: %s", fallbackInj.UnsupportedReason)
	}
	for _, mustStrip := range []string{"/dev/dri/renderD129", "/dev/dri/renderD131", "/dev/dri/renderD132"} {
		if !slices.Contains(fallbackInj.Grant.Replaces.Devices, mustStrip) {
			t.Fatalf("unselected sysfs node %q missing when /dev/dri listing fails: %v", mustStrip, fallbackInj.Grant.Replaces.Devices)
		}
	}
}

func TestMarsGrantRefusalBranches(t *testing.T) {
	t.Run("missing baseline, bad indexes, unknown view, unhealthy, drift", func(t *testing.T) {
		p := testMarsProber(t)
		if inj := p.marsGrantForIndexes([]int{0}, agentruntime.ViewHost); !strings.Contains(inj.UnsupportedReason, "baseline") {
			t.Fatalf("expected baseline refusal, got %+v", inj)
		}
		if _, err := p.Probe(context.Background()); err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
		if inj := p.marsGrantForIndexes([]int{-1}, agentruntime.ViewHost); !strings.Contains(inj.UnsupportedReason, "invalid") {
			t.Fatalf("expected negative index refusal, got %+v", inj)
		}
		if inj := p.marsGrantForIndexes([]int{0, 0}, agentruntime.ViewHost); !strings.Contains(inj.UnsupportedReason, "duplicate") {
			t.Fatalf("expected duplicate index refusal, got %+v", inj)
		}
		if inj := p.marsGrantForIndexes([]int{0}, agentruntime.DeviceView(0)); !strings.Contains(inj.UnsupportedReason, "device view") {
			t.Fatalf("expected unknown device view refusal, got %+v", inj)
		}
		if inj := p.marsGrantForIndexes([]int{5}, agentruntime.ViewHost); !strings.Contains(inj.UnsupportedReason, "absent") {
			t.Fatalf("expected absent index refusal, got %+v", inj)
		}

		// Card becomes unhealthy (same UUID/BDF, non-Available state).
		p.run = func(_ context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "-L" {
				return "ht-smi version: 3.100.0\nGPU#0 X203 0001:05:00.0 Unavailable (UUID: GPU-00000000-0000-4000-8000-000000000203, reason: ECC fault)\n", nil
			}
			return "", os.ErrInvalid
		}
		if inj := p.marsGrantForIndexes([]int{0}, agentruntime.ViewHost); !strings.Contains(inj.UnsupportedReason, "not available") {
			t.Fatalf("expected unhealthy card refusal, got %+v", inj)
		}

		// Drift after probe baseline changes.
		p.run = func(_ context.Context, args ...string) (string, error) {
			if strings.Join(args, " ") == "-L" {
				return "ht-smi version: 3.100.0\nGPU#0 X203 0001:06:00.0 Available (UUID: GPU-00000000-0000-4000-8000-000000000999)\n", nil
			}
			return "", os.ErrInvalid
		}
		if inj := p.marsGrantForIndexes([]int{0}, agentruntime.ViewHost); !strings.Contains(inj.UnsupportedReason, "changed") {
			t.Fatalf("expected drift refusal, got %+v", inj)
		}
	})

	t.Run("PCI vendor mismatch, ambiguous render nodes, non-char device, major/minor mismatch, missing /dev/htcd", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*MarsProber)
			want   string
		}{
			{
				name: "wrong PCI vendor",
				mutate: func(p *MarsProber) {
					orig := p.readFile
					p.readFile = func(path string) ([]byte, error) {
						if strings.HasSuffix(path, "/vendor") {
							return []byte("0x10de\n"), nil
						}
						return orig(path)
					}
				},
				want: "PCI vendor",
			},
			{
				name: "ambiguous render nodes",
				mutate: func(p *MarsProber) {
					orig := p.readDir
					p.readDir = func(path string) ([]os.DirEntry, error) {
						if strings.HasSuffix(path, "/drm") {
							return []os.DirEntry{marsFakeDirEntry{"renderD132"}, marsFakeDirEntry{"renderD133"}}, nil
						}
						return orig(path)
					}
				},
				want: "ambiguous",
			},
			{
				name: "non-char render device",
				mutate: func(p *MarsProber) {
					orig := p.stat
					p.stat = func(path string) (os.FileInfo, error) {
						if path == "/dev/dri/renderD132" {
							return marsFakeCharInfo{name: "renderD132", mode: os.ModeSymlink | 0o777}, nil
						}
						return orig(path)
					}
				},
				want: "not a character device",
			},
			{
				name: "major/minor mismatch",
				mutate: func(p *MarsProber) {
					orig := p.stat
					p.stat = func(path string) (os.FileInfo, error) {
						if path == "/dev/dri/renderD132" {
							return marsFakeCharInfo{name: "renderD132", rdev: marsMakeDev(226, 999)}, nil
						}
						return orig(path)
					}
				},
				want: "major/minor mismatch",
			},
			{
				name: "missing /dev/htcd",
				mutate: func(p *MarsProber) {
					orig := p.stat
					p.stat = func(path string) (os.FileInfo, error) {
						if path == "/dev/htcd" {
							return nil, os.ErrNotExist
						}
						return orig(path)
					}
				},
				want: "/dev/htcd",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := testMarsProber(t)
				if _, err := p.Probe(context.Background()); err != nil {
					t.Fatalf("Probe failed: %v", err)
				}
				tc.mutate(p)
				inj := p.marsGrantForIndexes([]int{0}, agentruntime.ViewHost)
				if !strings.Contains(inj.UnsupportedReason, tc.want) {
					t.Fatalf("expected refusal containing %q, got %+v", tc.want, inj)
				}
			})
		}
	})
}
