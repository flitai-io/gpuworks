package gpu

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/accelerator/kunlunvxpu"
)

const kunlunOAMVF = "P800 OAM VF"

var errKunlunSplitPF = errors.New("P800 physical function is serving virtual functions")

func (p *KunlunProber) kunlunVFCount(bdf string) (int, error) {
	raw, err := p.read("/sys/bus/pci/devices/" + bdf + "/sriov_numvfs")
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid sriov_numvfs for %s", bdf)
	}
	return n, nil
}

// Read through the kernel link. VF addresses and xpu minors need not be adjacent.
func (p *KunlunProber) kunlunLinkedSlot(bdf, link string) (string, error) {
	raw, err := p.read("/sys/bus/pci/devices/" + bdf + "/" + link + "/uevent")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if slot, ok := strings.CutPrefix(line, "PCI_SLOT_NAME="); ok && kunlunBDF.MatchString(slot) {
			return accelerator.NormalizeBDF(slot), nil
		}
	}
	return "", fmt.Errorf("missing PCI_SLOT_NAME at %s/%s", bdf, link)
}

// Classify the driver row for both inventory and the fresh launch grant.
// The operator owns the pool lifetime. Starting a workload never changes a PF.
func (p *KunlunProber) kunlunVFParent(c kunlunCard, inv kunlunInventory) (string, error) {
	parent, err := p.kunlunLinkedSlot(c.BDF, "physfn")
	if !strings.EqualFold(strings.TrimSpace(c.Name), "P800 VF") {
		if err == nil {
			return "", fmt.Errorf("unexpected VF model %q on %s", c.Name, c.BDF)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		count, err := p.kunlunVFCount(c.BDF)
		if errors.Is(err, os.ErrNotExist) {
			// If this inventory includes virtual functions, a missing
			// counter cannot establish that this PF is available.
			for _, row := range inv.Cards {
				if strings.EqualFold(row.Name, "P800 VF") {
					return "", fmt.Errorf("cannot verify SR-IOV state of %s with VFs present", c.BDF)
				}
			}
			return "", nil // legacy whole-card host without SR-IOV controls
		}
		if count > 0 {
			return "", errKunlunSplitPF
		}
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("cannot verify parent of %s: %w", c.BDF, err)
	}
	for _, pf := range inv.Cards {
		pfMemory := kunlunMemoryBytes(pf.Total)
		counts := accelerator.NativeVFCounts(p.Vendor(), pf.Name, pf.Arch, pfMemory)
		if pf.BDF != parent || pf.invalid != "" || len(counts) == 0 {
			continue
		}
		if !accelerator.HealthSchedulable(accelerator.HealthLevel(pf.healthCode())) {
			return "", fmt.Errorf("parent %s is not healthy", parent)
		}
		count, err := p.kunlunVFCount(parent)
		if err != nil || !slices.Contains(counts, count) {
			return "", fmt.Errorf("cannot verify supported VF count on %s (count %d, error %v)", parent, count, err)
		}
		return p.kunlunVFPoolMember(c, parent, count, pfMemory, inv)
	}
	return "", fmt.Errorf("cannot verify supported VF parent %s for VF %s", parent, c.BDF)
}

// Check the requested function and any other provisioned sibling visible in
// the inventory. A missing link is never used to identify a member by index.
func (p *KunlunProber) kunlunVFPoolMember(c kunlunCard, parent string, count int, pfMemory int64, inv kunlunInventory) (string, error) {
	var requests []int64
	found := false
	for i := range count {
		slot, err := p.kunlunLinkedSlot(parent, "virtfn"+strconv.Itoa(i))
		if err != nil {
			continue
		}
		for _, row := range inv.Cards {
			if row.BDF != slot {
				continue
			}
			capacity := kunlunMemoryBytes(row.Total)
			if row.invalid != "" || !strings.EqualFold(row.Name, "P800 VF") || capacity != pfMemory/int64(count) {
				return "", fmt.Errorf("invalid VF identity or capacity at %s on %s", slot, parent)
			}
			requests = append(requests, capacity>>20)
			if slot == c.BDF {
				found = true
			}
		}
	}
	if !found {
		return "", fmt.Errorf("VF %s missing from parent %s virtfn links", c.BDF, parent)
	}
	_, slots, err := kunlunvxpu.Pool(requests)
	if err != nil || slots != count {
		return "", fmt.Errorf("HAMi pool layout on %s disagrees with the %d configured VFs", parent, count)
	}
	return parent, nil
}

// The field-observed Baidu VF identity applies only after kunlunVF verified
// the inventory and reciprocal PF links. Read the PF IDs through that VF.
func (p *KunlunProber) kunlunOAMVFIdentity(base, vendor, device string) bool {
	parentVendor, err := p.read(base + "/physfn/vendor")
	if err != nil {
		return false
	}
	parentDevice, err := p.read(base + "/physfn/device")
	return err == nil && accelerator.KunlunOAMVFPCIIdentity(vendor, device, string(parentVendor), string(parentDevice))
}
