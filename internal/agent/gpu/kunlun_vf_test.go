package gpu

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

func TestKunlunDockerVFPool(t *testing.T) {
	const pf = "0000:03:00.0"
	for _, count := range []int{2, 4} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			p, raw := kunlunFixture(t)
			files := map[string]string{pf + "/sriov_numvfs": strconv.Itoa(count)}
			var xml strings.Builder
			fmt.Fprintf(&xml, "<xpu_smi_log><attached_xpus>%d</attached_xpus>", count+1)
			for i := 0; i <= count; i++ {
				slot, name, mem, ecc := pf, "P800 OAM", 98304, "0"
				if i != 0 {
					// A VF's ordinal is not necessarily its bus function or minor.
					slot = fmt.Sprintf("0000:04:%02x.0", i)
					name, mem, ecc = "P800 VF", 98304/count, "N/A"
					files[slot+"/physfn/uevent"] = "PCI_SLOT_NAME=" + pf + "\n"
					files[pf+"/virtfn"+strconv.Itoa(i-1)+"/uevent"] = "PCI_SLOT_NAME=" + slot + "\n"
				}
				files[slot+"/vendor"] = "0x1d22"
				files[slot+"/device"] = "0x3688"
				if i != 0 {
					files[slot+"/device"] = "0x3690"
					files[slot+"/physfn/vendor"] = "0x1d22"
					files[slot+"/physfn/device"] = "0x3688"
				}
				files[fmt.Sprintf("%s/kunlun/xpu%d/dev", slot, i)] = fmt.Sprintf("195:%d", i)
				fmt.Fprintf(&xml, "<xpu><product_name>%s</product_name><product_brand>KUNLUNXIN</product_brand><product_architecture>KL3</product_architecture><uuid>GPU-%d</uuid><minor_number>%d</minor_number><pci><pci_bus_id>%s</pci_bus_id></pci><fb_memory_usage><total>%d MiB</total></fb_memory_usage><ecc_errors><volatile><dram_uncorrectable>%s</dram_uncorrectable></volatile></ecc_errors></xpu>", name, i, i, slot, mem, ecc)
			}
			*raw = xml.String() + "</xpu_smi_log>"
			read := p.readFile
			p.readFile = func(path string) ([]byte, error) {
				if value, ok := files[strings.TrimPrefix(path, "/sys/bus/pci/devices/")]; ok {
					return []byte(value), nil
				}
				return read(path)
			}
			stat := p.stat
			p.stat = func(path string) (os.FileInfo, error) {
				if n, err := strconv.Atoi(strings.TrimPrefix(path, "/dev/xpu")); err == nil && n >= 0 && n <= count {
					return kunlunDeviceInfo{minor: n, major: 195, mode: os.ModeDevice | os.ModeCharDevice}, nil
				}
				return stat(path)
			}
			cards, err := p.Probe(t.Context())
			if err != nil || len(cards) != count+1 || cards[0].Healthy || cards[0].Ownership != accelerator.CardHeldElsewhere {
				t.Fatalf("pool roster %+v: %v", cards, err)
			}
			grant := func(driver string, nodes int, indices ...int) RuntimeInjection {
				return p.RuntimeInjectionForLaunch(t.Context(), InjectionRequest{Indexes: indices, Runtime: runtime.TargetNamed(driver), NNodes: nodes})
			}
			for i := 1; i <= count; i++ {
				card := cards[i]
				r := grant("docker", 1, i)
				path := fmt.Sprintf("/dev/xpu%d", i)
				if !card.Healthy || card.HealthCode != "" || !strings.Contains(card.HealthMessage, "pf.dram_uncorrectable=0") ||
					card.Name != kunlunOAMVF || card.PhysicalFunctionBDF != pf || card.MemoryTotalBytes != (96<<30)/int64(count) || r.UnsupportedReason != "" ||
					len(r.Grant.Devices) != 2 || r.Grant.Devices[0].Path != path || r.Grant.Devices[1].Path != "/dev/xpuctrl" ||
					!slices.Contains(r.Grant.Replaces.Devices, "/dev/xpu0") || r.Env["GPUWORKS_XPU_VF_BDF"] != card.PCIeBDF || r.Env["GPUWORKS_XPU_VF_BYTES"] != strconv.FormatInt(card.MemoryTotalBytes, 10) {
					t.Fatalf("VF %d: %+v grant %+v", i, card, r)
				}
			}
			reject := func(r RuntimeInjection) {
				t.Helper()
				if r.UnsupportedReason == "" || len(r.Grant.Devices) != 0 {
					t.Fatalf("unexpected grant %+v", r)
				}
			}
			reject(grant("docker", 1, 0))
			reject(grant("docker", 1, 1, 2))
			reject(grant("docker", 2, 1))
			reject(grant("nerdctl", 1, 1))
			if count == 4 {
				slot := cards[1].PCIeBDF
				for _, key := range []string{"/device", "/physfn/vendor", "/physfn/device", "/kunlun/xpu1/dev"} {
					prior := files[slot+key]
					files[slot+key] = "0xffff"
					reject(grant("docker", 1, 1))
					fresh, err := p.Probe(t.Context())
					if err != nil || len(fresh) != count+1 {
						t.Fatalf("probe with invalid VF %s: %+v, %v", key, fresh, err)
					}
					if fresh[1].Healthy || fresh[1].PhysicalFunctionBDF != "" || !fresh[2].Healthy {
						t.Fatalf("invalid VF %s was advertised or valid sibling was rejected: %+v", key, fresh)
					}
					files[slot+key] = prior
					if _, err := p.Probe(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
			}
			reject(p.RuntimeInjectionForDriver([]int{1}, runtime.Target{Name: "docker", View: runtime.ViewHost}))
			saved := *raw
			*raw = strings.Replace(saved, "<uuid>GPU-1</uuid>", "<uuid>GPU-1</uuid><temperature><xpu_temp>Unknown Error</xpu_temp></temperature>", 1)
			if got, err := p.Probe(t.Context()); err != nil || len(got) != count+1 || got[1].HealthCode != accelerator.HealthTelemetryUnavailable {
				t.Fatalf("parent ECC masked a VF sensor failure: %+v, %v", got, err)
			}
			*raw = saved
			for _, tc := range []struct {
				from, to, want string
			}{
				{"0", "N/A", accelerator.HealthTelemetryUnavailable},
				{"0", "1", accelerator.HealthInventoryInvalid},
				{"N/A", "unknown", accelerator.HealthTelemetryUnavailable},
				{"N/A", "3", accelerator.HealthMemoryUncorrectable},
			} {
				const tag = "<dram_uncorrectable>"
				*raw = strings.Replace(saved, tag+tc.from, tag+tc.to, 1)
				got, err := p.Probe(t.Context())
				if err != nil || len(got) != count+1 || got[1].HealthCode != tc.want {
					t.Fatalf("ECC %s -> %s: want %s, got %+v, err=%v", tc.from, tc.to, tc.want, got, err)
				}
			}
			*raw = saved
			if _, err := p.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			*raw = strings.Replace(saved, "P800 OAM", "P800 PCIe", 1)
			reject(grant("docker", 1, 1))
			*raw = saved
			files[pf+"/sriov_numvfs"] = "0"
			reject(grant("docker", 1, 1))
			files[pf+"/sriov_numvfs"] = strconv.Itoa(count)
			delete(files, pf+"/virtfn0/uevent")
			reject(grant("docker", 1, 1))
			if r := grant("docker", 1, 2); r.UnsupportedReason != "" {
				t.Fatalf("sibling lost: %s", r.UnsupportedReason)
			}
		})
	}
}
