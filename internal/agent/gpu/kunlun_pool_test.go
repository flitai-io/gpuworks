package gpu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestKunlunVFPoolTransitions(t *testing.T) {
	for _, size := range []int{2, 4} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			p, raw := kunlunFixture(t)
			const pf = "0000:03:00.0"
			var files map[string]string
			writes := 0
			publish := func(n int) {
				files = map[string]string{pf + "/sriov_numvfs": strconv.Itoa(n), pf + "/sriov_totalvfs": "4"}
				xml := fmt.Sprintf("<xpu_smi_log><attached_xpus>%d</attached_xpus>", n+1)
				for i := 0; i <= n; i++ {
					bdf := fmt.Sprintf("0000:03:00.%d", i)
					name, mem, dev := "P800 OAM", 98304, "0x3688"
					if i > 0 {
						name, mem, dev = "P800 VF", 98304/n, "0x3690"
						files[pf+"/virtfn"+strconv.Itoa(i-1)+"/uevent"] = "PCI_SLOT_NAME=" + bdf
						files[bdf+"/physfn/uevent"] = "PCI_SLOT_NAME=" + pf
						files[bdf+"/physfn/vendor"] = "0x1d22"
						files[bdf+"/physfn/device"] = "0x3688"
					}
					files[bdf+"/vendor"] = "0x1d22"
					files[bdf+"/device"] = dev
					files[fmt.Sprintf("%s/kunlun/xpu%d/dev", bdf, i)] = fmt.Sprintf("195:%d", i)
					xml += fmt.Sprintf(`<xpu><product_name>%s</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-%d</uuid><minor_number>%d</minor_number><pci><pci_bus_id>%s</pci_bus_id></pci><fb_memory_usage><total>%d MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>0</dram_uncorrectable></volatile></ecc_errors></xpu>`, name, i, i, bdf, mem)
				}
				*raw = xml + "</xpu_smi_log>"
			}
			p.readFile = func(path string) ([]byte, error) {
				v, found := files[strings.TrimPrefix(path, "/sys/bus/pci/devices/")]
				if !found {
					return nil, os.ErrNotExist
				}
				return []byte(v), nil
			}
			p.stat = func(path string) (os.FileInfo, error) {
				i, err := strconv.Atoi(strings.TrimPrefix(path, "/dev/xpu"))
				return kunlunDeviceInfo{minor: i, major: 195, mode: os.ModeDevice | os.ModeCharDevice}, err
			}
			publish(0)
			zero := 0
			req := proto.VFPoolChange{UUID: "GPU-0", BDF: pf, From: &zero, To: &size}
			busy := ""
			change := func() error {
				return p.changePool(t.Context(), req, func(id string) bool { return id == busy }, func(b string, n int) error {
					if b != pf {
						t.Fatal(b)
					}
					writes++
					publish(n)
					return nil
				})
			}
			files[pf+"/device"] = "0x3687"
			if change() == nil {
				t.Fatal("unverified PF")
			}
			publish(0)
			busy = "pci:" + pf
			if !errors.Is(change(), errPoolOccupied) {
				t.Fatal("busy PF")
			}
			busy = ""
			if err := change(); err != nil {
				t.Fatal(err)
			}
			if change() == nil {
				t.Fatal("stale request")
			}
			req.From, req.To = &size, &zero
			files["0000:03:00.2/device"] = "0x3688"
			if change() == nil {
				t.Fatal("wrong sibling PCI device")
			}
			publish(size)
			busy = "pci:0000:03:00.2"
			if !errors.Is(change(), errPoolOccupied) {
				t.Fatal("busy sibling")
			}
			busy = ""
			*raw = strings.Replace(*raw, "<used>0 MiB", "<used>1 MiB", 1)
			if !errors.Is(change(), errPoolOccupied) {
				t.Fatal("foreign allocation")
			}
			publish(size)
			delete(files, pf+"/virtfn1/uevent")
			if change() == nil {
				t.Fatal("missing VF")
			}
			publish(size)
			if err := change(); err != nil || writes != 2 {
				t.Fatalf("restore %v writes=%d", err, writes)
			}
			req.From, req.To = &zero, &size
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// A successful write without any new devices is not a successful split.
			err := p.changePool(ctx, req, func(string) bool { return false }, func(string, int) error {
				writes++
				cancel()
				return nil
			})
			if err == nil || writes != 3 {
				t.Fatal("unverified change must fail without a second write")
			}
		})
	}
}

func TestKunlunVFPoolRefusesAlternateHostRoot(t *testing.T) {
	p := &KunlunProber{hostRoot: t.TempDir()}
	want := &proto.RPCError{Code: proto.ErrorVFPoolUnsupported}
	if p.VFPoolSupported("docker") {
		t.Fatal("advertised a read-only host")
	}
	if _, err := p.ChangeVFPool(t.Context(), proto.VFPoolChange{}, nil); !errors.Is(err, want) {
		t.Fatal(err)
	}
	if err := p.writeVFCount("ffff:ff:1f.7", 4); !errors.Is(err, want) {
		t.Fatal(err)
	}
	nonLinux := &KunlunProber{platform: func() accelerator.HostRuntime { return accelerator.HostRuntime{OS: "darwin", Arch: "arm64"} }}
	if nonLinux.vfPoolHostAllowed() || nonLinux.VFPoolSupported("docker") {
		t.Fatal("advertised VF maintenance on unsupported OS/arch")
	}
	if _, err := nonLinux.ChangeVFPool(t.Context(), proto.VFPoolChange{}, nil); !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestKunlunVFPoolRefreshesProbeBaseline(t *testing.T) {
	p, raw := kunlunFixture(t)
	const pf = "0000:03:00.0"
	files := map[string]string{
		pf + "/sriov_numvfs":    "2",
		pf + "/vendor":          "0x1d22",
		pf + "/device":          "0x3688",
		pf + "/kunlun/xpu0/dev": "195:0",
	}
	xml := "<xpu_smi_log><attached_xpus>3</attached_xpus>" +
		`<xpu><product_name>P800 OAM</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-0</uuid><minor_number>0</minor_number><pci><pci_bus_id>0000:03:00.0</pci_bus_id></pci><fb_memory_usage><total>98304 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>0</dram_uncorrectable></volatile></ecc_errors></xpu>`
	for i := 1; i <= 2; i++ {
		slot := fmt.Sprintf("0000:03:00.%d", i)
		files[pf+"/virtfn"+strconv.Itoa(i-1)+"/uevent"] = "PCI_SLOT_NAME=" + slot
		files[slot+"/physfn/uevent"] = "PCI_SLOT_NAME=" + pf
		files[slot+"/physfn/vendor"] = "0x1d22"
		files[slot+"/physfn/device"] = "0x3688"
		files[slot+"/vendor"] = "0x1d22"
		files[slot+"/device"] = "0x3690"
		files[fmt.Sprintf("%s/kunlun/xpu%d/dev", slot, i)] = fmt.Sprintf("195:%d", i)
		xml += fmt.Sprintf(`<xpu><product_name>P800 VF</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-%d</uuid><minor_number>%d</minor_number><pci><pci_bus_id>%s</pci_bus_id></pci><fb_memory_usage><total>49152 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>N/A</dram_uncorrectable></volatile></ecc_errors></xpu>`, i, i, slot)
	}
	*raw = xml + "</xpu_smi_log>"
	p.readFile = func(path string) ([]byte, error) {
		v, found := files[strings.TrimPrefix(path, "/sys/bus/pci/devices/")]
		if !found {
			return nil, os.ErrNotExist
		}
		return []byte(v), nil
	}
	p.stat = func(path string) (os.FileInfo, error) {
		i, err := strconv.Atoi(strings.TrimPrefix(path, "/dev/xpu"))
		return kunlunDeviceInfo{minor: i, major: 195, mode: os.ModeDevice | os.ModeCharDevice}, err
	}
	// Calling refreshSeenAfterVFPool with an already-canceled parent context
	// must still publish the updated VFs into p.seen.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	p.refreshSeenAfterVFPool(canceled)
	seen := p.seen.all()
	if len(seen) != 3 || seen[0].Ownership != accelerator.CardHeldElsewhere || seen[1].PhysicalFunctionBDF != pf || seen[2].PhysicalFunctionBDF != pf {
		t.Fatalf("stale p.seen after VF pool change: %+v", seen)
	}
}

func TestKunlunP800OAMCapturedVFFixtures(t *testing.T) {
	readFixture := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	wholeXML := string(readFixture("kunlun-p800-oam-whole-20261225.xml"))
	split4XML := string(readFixture("kunlun-p800-oam-split4-20261225.xml"))
	split2XML := string(readFixture("kunlun-p800-oam-split2-20261225.xml"))
	var sysfsDoc struct {
		PFBDF    string            `json:"pf_bdf"`
		DevMajor int               `json:"dev_major"`
		Sysfs    map[string]string `json:"sysfs"`
	}
	if err := json.Unmarshal(readFixture("kunlun-p800-oam-split4-20261225-sysfs.json"), &sysfsDoc); err != nil {
		t.Fatal(err)
	}
	const pfUUID = "GPU-00000000-0000-5000-8000-000000000008"
	pf := sysfsDoc.PFBDF
	curCount := 0
	curXML := wholeXML

	p := &KunlunProber{
		lookPath: func(string) (string, error) { return "/usr/bin/xpu-smi", nil },
		command: func(_ context.Context, args ...string) (string, error) {
			if len(args) == 2 && args[0] == "-q" && args[1] == "-x" {
				return curXML, nil
			}
			return "", errors.New("unexpected command")
		},
		readFile: func(path string) ([]byte, error) {
			if path == "/sys/class/kunlun/xpuctrl/dev" {
				return []byte(fmt.Sprintf("%d:255\n", sysfsDoc.DevMajor)), nil
			}
			rel := strings.TrimPrefix(path, "/sys/bus/pci/devices/")
			if rel == pf+"/sriov_numvfs" {
				return []byte(strconv.Itoa(curCount) + "\n"), nil
			}
			// Hide virtfn{i} and VF sysfs entries beyond curCount.
			if strings.HasPrefix(rel, pf+"/virtfn") {
				rest := strings.TrimPrefix(rel, pf+"/virtfn")
				if idxStr, _, ok := strings.Cut(rest, "/"); ok {
					if idx, err := strconv.Atoi(idxStr); err == nil && idx >= curCount {
						return nil, os.ErrNotExist
					}
				}
			}
			for i := curCount; i < 4; i++ {
				if strings.HasPrefix(rel, fmt.Sprintf("0000:a5:00.%d/", i+1)) {
					return nil, os.ErrNotExist
				}
			}
			if v, ok := sysfsDoc.Sysfs[rel]; ok {
				return []byte(v), nil
			}
			return nil, os.ErrNotExist
		},
		stat: func(path string) (os.FileInfo, error) {
			if path == "/dev/xpuctrl" {
				return kunlunDeviceInfo{major: sysfsDoc.DevMajor, minor: 255, mode: os.ModeDevice | os.ModeCharDevice}, nil
			}
			if strings.HasPrefix(path, "/dev/xpu") {
				minor, err := strconv.Atoi(strings.TrimPrefix(path, "/dev/xpu"))
				if err != nil || minor < 0 || minor >= 8+curCount {
					return nil, os.ErrNotExist
				}
				return kunlunDeviceInfo{major: sysfsDoc.DevMajor, minor: minor, mode: os.ModeDevice | os.ModeCharDevice}, nil
			}
			return nil, os.ErrNotExist
		},
	}

	setCount := func(n int) {
		curCount = n
		switch n {
		case 0:
			curXML = wholeXML
		case 2:
			curXML = split2XML
		case 4:
			curXML = split4XML
		default:
			t.Fatalf("unexpected count %d", n)
		}
	}

	for _, target := range []int{4, 2} {
		t.Run(fmt.Sprintf("0-to-%d-to-0", target), func(t *testing.T) {
			setCount(0)
			cards, err := p.Probe(t.Context())
			if err != nil || len(cards) != 8 {
				t.Fatalf("whole probe: len=%d err=%v", len(cards), err)
			}
			if !cards[7].Healthy || cards[7].PCIeBDF != pf || cards[7].UUID != pfUUID || cards[7].Ownership != "" {
				t.Fatalf("whole PF: %+v", cards[7])
			}

			zero, want := 0, target
			splitReq := proto.VFPoolChange{UUID: pfUUID, BDF: pf, From: &zero, To: &want}
			if err := p.changePool(t.Context(), splitReq, func(string) bool { return false }, func(b string, n int) error {
				if b != pf || n != target {
					t.Fatalf("write(%s, %d)", b, n)
				}
				setCount(n)
				return nil
			}); err != nil {
				t.Fatalf("split 0->%d failed on captured fixture: %v", target, err)
			}

			splitCards, err := p.Probe(t.Context())
			if err != nil || len(splitCards) != 8+target {
				t.Fatalf("split probe: len=%d err=%v", len(splitCards), err)
			}
			if splitCards[7].Healthy || splitCards[7].Ownership != accelerator.CardHeldElsewhere {
				t.Fatalf("split PF must be held elsewhere: %+v", splitCards[7])
			}
			wantBytes := int64(96<<30) / int64(target)
			for i := 8; i < 8+target; i++ {
				vf := splitCards[i]
				if !vf.Healthy || vf.Name != kunlunOAMVF || vf.PhysicalFunctionBDF != pf || vf.MemoryTotalBytes != wantBytes {
					t.Fatalf("captured VF %d: %+v", i, vf)
				}
				inj := p.RuntimeInjectionForLaunch(t.Context(), InjectionRequest{Indexes: []int{i}, Runtime: runtime.TargetNamed("docker"), NNodes: 1})
				if inj.UnsupportedReason != "" || len(inj.Grant.Devices) != 2 || inj.Grant.Devices[0].Path != fmt.Sprintf("/dev/xpu%d", i) ||
					!slices.Contains(inj.Grant.Replaces.Devices, "/dev/xpu0") || inj.Env["GPUWORKS_XPU_VF_BDF"] != vf.PCIeBDF || inj.Env["GPUWORKS_XPU_VF_BYTES"] != strconv.FormatInt(wantBytes, 10) {
					t.Fatalf("VF %d injection: %+v", i, inj)
				}
			}
			if pfInj := p.RuntimeInjectionForLaunch(t.Context(), InjectionRequest{Indexes: []int{7}, Runtime: runtime.TargetNamed("docker"), NNodes: 1}); pfInj.UnsupportedReason == "" {
				t.Fatalf("split PF must be rejected: %+v", pfInj)
			}

			restoreReq := proto.VFPoolChange{UUID: pfUUID, BDF: pf, From: &want, To: &zero}
			if err := p.changePool(t.Context(), restoreReq, func(string) bool { return false }, func(b string, n int) error {
				if b != pf || n != 0 {
					t.Fatalf("restore write(%s, %d)", b, n)
				}
				setCount(0)
				return nil
			}); err != nil {
				t.Fatalf("restore %d->0 failed on captured fixture: %v", target, err)
			}
		})
	}
}

func TestKunlunVFPoolNormalizesBDFAndClassifiesPreVsPostWriteErrors(t *testing.T) {
	p, raw := kunlunFixture(t)
	const pf = "0000:a5:00.0"
	files := map[string]string{
		pf + "/sriov_numvfs":    "0",
		pf + "/sriov_totalvfs":  "4",
		pf + "/vendor":          "0x1d22",
		pf + "/device":          "0x3688",
		pf + "/kunlun/xpu0/dev": "195:0",
	}
	wholeXML := func(ecc string) string {
		return fmt.Sprintf(`<xpu_smi_log><attached_xpus>1</attached_xpus><xpu><product_name>P800 OAM</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-0</uuid><minor_number>0</minor_number><pci><pci_bus_id>%s</pci_bus_id></pci><fb_memory_usage><total>98304 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>%s</dram_uncorrectable></volatile></ecc_errors></xpu></xpu_smi_log>`, pf, ecc)
	}
	*raw = wholeXML("0")
	p.readFile = func(path string) ([]byte, error) {
		v, found := files[strings.TrimPrefix(path, "/sys/bus/pci/devices/")]
		if !found {
			return nil, os.ErrNotExist
		}
		return []byte(v), nil
	}
	p.stat = func(path string) (os.FileInfo, error) {
		i, err := strconv.Atoi(strings.TrimPrefix(path, "/dev/xpu"))
		return kunlunDeviceInfo{minor: i, major: 195, mode: os.ModeDevice | os.ModeCharDevice}, err
	}

	// Uppercase 8-digit domain BDF must normalize before lookup and write.
	zero, four, badCount := 0, 4, 3
	writes := 0
	var wroteBDF string
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := proto.VFPoolChange{UUID: "GPU-0", BDF: "00000000:A5:00.0", From: &zero, To: &four}
	err := p.changePool(ctx, req, func(string) bool { return false }, func(b string, n int) error {
		writes++
		wroteBDF = b
		cancel() // simulate post-write unverified state
		return nil
	})
	if writes != 1 || wroteBDF != pf {
		t.Fatalf("wrote (%q, count=%d), want normalized %q once (err=%v)", wroteBDF, writes, pf, err)
	}
	if err == nil || errors.Is(err, errPoolRejected) || errors.Is(err, errPoolOccupied) {
		t.Fatalf("post-write timeout must not be classified as pre-write rejection or busy: %v", err)
	}

	// Pre-write rejections must map to VF_POOL_INVALID via ChangeVFPool without touching sysfs.
	p.hostRoot = ""
	p.platform = func() accelerator.HostRuntime { return accelerator.HostRuntime{OS: "linux", Arch: "amd64"} }
	cases := []struct {
		name  string
		setup func() proto.VFPoolChange
	}{
		{
			name: "unsupported split count",
			setup: func() proto.VFPoolChange {
				*raw = wholeXML("0")
				files[pf+"/sriov_numvfs"] = "0"
				files[pf+"/sriov_totalvfs"] = "4"
				return proto.VFPoolChange{UUID: "GPU-0", BDF: "00000000:A5:00.0", From: &zero, To: &badCount}
			},
		},
		{
			name: "stale from_count",
			setup: func() proto.VFPoolChange {
				*raw = wholeXML("0")
				files[pf+"/sriov_numvfs"] = "2"
				files[pf+"/sriov_totalvfs"] = "4"
				return proto.VFPoolChange{UUID: "GPU-0", BDF: pf, From: &zero, To: &four}
			},
		},
		{
			name: "unhealthy PF",
			setup: func() proto.VFPoolChange {
				*raw = wholeXML("1")
				files[pf+"/sriov_numvfs"] = "0"
				files[pf+"/sriov_totalvfs"] = "4"
				return proto.VFPoolChange{UUID: "GPU-0", BDF: pf, From: &zero, To: &four}
			},
		},
		{
			name: "insufficient sriov_totalvfs",
			setup: func() proto.VFPoolChange {
				*raw = wholeXML("0")
				files[pf+"/sriov_numvfs"] = "0"
				files[pf+"/sriov_totalvfs"] = "2"
				return proto.VFPoolChange{UUID: "GPU-0", BDF: pf, From: &zero, To: &four}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup()
			_, err := p.ChangeVFPool(t.Context(), r, func(string) bool { return false })
			var rpcErr *proto.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != proto.ErrorVFPoolInvalid {
				t.Fatalf("got err=%v, want %s", err, proto.ErrorVFPoolInvalid)
			}
		})
	}
}

func TestKunlunVFPoolRefreshBypassesCachedCLI(t *testing.T) {
	dir := t.TempDir()
	const pf = "0000:03:00.0"
	stateFile := filepath.Join(dir, "xpu.xml")
	fakeBin := filepath.Join(dir, "xpu-smi")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\ncat \""+stateFile+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	wholeXML := `<xpu_smi_log><attached_xpus>1</attached_xpus><xpu><product_name>P800 OAM</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-0</uuid><minor_number>0</minor_number><pci><pci_bus_id>0000:03:00.0</pci_bus_id></pci><fb_memory_usage><total>98304 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>0</dram_uncorrectable></volatile></ecc_errors></xpu></xpu_smi_log>`
	splitXML := `<xpu_smi_log><attached_xpus>3</attached_xpus>` +
		`<xpu><product_name>P800 OAM</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-0</uuid><minor_number>0</minor_number><pci><pci_bus_id>0000:03:00.0</pci_bus_id></pci><fb_memory_usage><total>98304 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>0</dram_uncorrectable></volatile></ecc_errors></xpu>` +
		`<xpu><product_name>P800 VF</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-1</uuid><minor_number>1</minor_number><pci><pci_bus_id>0000:03:00.1</pci_bus_id></pci><fb_memory_usage><total>49152 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>N/A</dram_uncorrectable></volatile></ecc_errors></xpu>` +
		`<xpu><product_name>P800 VF</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-2</uuid><minor_number>2</minor_number><pci><pci_bus_id>0000:03:00.2</pci_bus_id></pci><fb_memory_usage><total>49152 MiB</total><used>0 MiB</used></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>N/A</dram_uncorrectable></volatile></ecc_errors></xpu></xpu_smi_log>`

	if err := os.WriteFile(stateFile, []byte(wholeXML), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		pf + "/sriov_numvfs":    "0",
		pf + "/vendor":          "0x1d22",
		pf + "/device":          "0x3688",
		pf + "/kunlun/xpu0/dev": "195:0",
	}
	p := &KunlunProber{
		readFile: func(path string) ([]byte, error) {
			v, found := files[strings.TrimPrefix(path, "/sys/bus/pci/devices/")]
			if !found {
				return nil, os.ErrNotExist
			}
			return []byte(v), nil
		},
		stat: func(path string) (os.FileInfo, error) {
			i, err := strconv.Atoi(strings.TrimPrefix(path, "/dev/xpu"))
			return kunlunDeviceInfo{minor: i, major: 195, mode: os.ModeDevice | os.ModeCharDevice}, err
		},
	}

	// Prime the cached CLI query with the pre-split whole-card XML.
	t.Cleanup(func() { InvalidateVendorCLI(fakeBin) })
	initial, err := p.Probe(t.Context())
	if err != nil || len(initial) != 1 {
		t.Fatalf("initial probe = %+v err=%v", initial, err)
	}
	// Simulate a previously slow CLI so QueryVendorCLIStdout would immediately
	// serve the cached pre-split XML unless InvalidateVendorCLI cleared it.
	vendorQueries.Lock()
	vendorBinaryLocked(fakeBin).outwaited = true
	vendorQueries.Unlock()
	t.Cleanup(func() {
		vendorQueries.Lock()
		delete(vendorQueries.binaries, binaryKey(fakeBin))
		vendorQueries.Unlock()
	})

	// Mutate backing XML and sysfs to the split layout while the cache still holds wholeXML.
	if err := os.WriteFile(stateFile, []byte(splitXML), 0o600); err != nil {
		t.Fatal(err)
	}
	files[pf+"/sriov_numvfs"] = "2"
	for i := 1; i <= 2; i++ {
		slot := fmt.Sprintf("0000:03:00.%d", i)
		files[pf+"/virtfn"+strconv.Itoa(i-1)+"/uevent"] = "PCI_SLOT_NAME=" + slot
		files[slot+"/physfn/uevent"] = "PCI_SLOT_NAME=" + pf
		files[slot+"/physfn/vendor"] = "0x1d22"
		files[slot+"/physfn/device"] = "0x3688"
		files[slot+"/vendor"] = "0x1d22"
		files[slot+"/device"] = "0x3690"
		files[fmt.Sprintf("%s/kunlun/xpu%d/dev", slot, i)] = fmt.Sprintf("195:%d", i)
	}

	// refreshSeenAfterVFPool must invalidate the CLI cache, bypass it, and
	// publish the 3 post-split cards into p.seen.
	p.refreshSeenAfterVFPool(t.Context())
	seen := p.seen.all()
	if len(seen) != 3 || seen[0].Ownership != accelerator.CardHeldElsewhere || seen[1].PhysicalFunctionBDF != pf || seen[2].PhysicalFunctionBDF != pf {
		t.Fatalf("refreshSeenAfterVFPool returned stale cached inventory: %+v", seen)
	}

	// A subsequent regular Probe (such as post-VF c.requestStatus) must also
	// immediately see the 3 post-split cards rather than stale cached XML.
	probed, err := p.Probe(t.Context())
	if err != nil || len(probed) != 3 || probed[0].Ownership != accelerator.CardHeldElsewhere || probed[1].PhysicalFunctionBDF != pf || probed[2].PhysicalFunctionBDF != pf {
		t.Fatalf("subsequent Probe returned stale cached inventory: %+v err=%v", probed, err)
	}
	seenAfter := p.seen.all()
	if len(seenAfter) != 3 || seenAfter[0].Ownership != accelerator.CardHeldElsewhere || seenAfter[1].PhysicalFunctionBDF != pf || seenAfter[2].PhysicalFunctionBDF != pf {
		t.Fatalf("subsequent Probe clobbered p.seen: %+v", seenAfter)
	}
}
