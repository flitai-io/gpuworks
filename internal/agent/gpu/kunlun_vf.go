package gpu

import (
	"errors"
	"fmt"
	"os"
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
func (p *KunlunProber) kunlunVF(c kunlunCard, inv kunlunInventory) (bool, error) {
	parent, err := p.kunlunLinkedSlot(c.BDF, "physfn")
	if !strings.EqualFold(strings.TrimSpace(c.Name), "P800 VF") {
		if err == nil {
			return false, fmt.Errorf("unexpected VF model %q on %s", c.Name, c.BDF)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		count, err := p.kunlunVFCount(c.BDF)
		if errors.Is(err, os.ErrNotExist) {
			// If this inventory includes virtual functions, a missing
			// counter cannot establish that this PF is available.
			for _, row := range inv.Cards {
				if strings.EqualFold(row.Name, "P800 VF") {
					return false, fmt.Errorf("cannot verify SR-IOV state of %s with VFs present", c.BDF)
				}
			}
			return false, nil // legacy whole-card host without SR-IOV controls
		}
		if count > 0 {
			return false, errKunlunSplitPF
		}
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("cannot verify parent of %s: %w", c.BDF, err)
	}
	for _, pf := range inv.Cards {
		if pf.BDF != parent || pf.invalid != "" || !strings.EqualFold(pf.Name, "P800 OAM") ||
			!strings.EqualFold(pf.Arch, "KL3") || kunlunMemoryBytes(pf.Total) != 96<<30 {
			continue
		}
		if ecc, _ := strconv.ParseUint(strings.TrimSpace(pf.ECC), 10, 64); ecc != 0 {
			return false, fmt.Errorf("parent %s has uncorrectable ECC errors", parent)
		}
		count, err := p.kunlunVFCount(parent)
		if err != nil || (count != 2 && count != 4) {
			return false, fmt.Errorf("cannot verify supported VF count on %s (count %d, error %v)", parent, count, err)
		}
		return p.kunlunVFPoolMember(c, parent, count, inv)
	}
	return false, fmt.Errorf("cannot verify 96 GiB P800 OAM/KL3 parent %s for VF %s", parent, c.BDF)
}

// Check the requested function and any other provisioned sibling visible in
// the inventory. A missing link is never used to identify a member by index.
func (p *KunlunProber) kunlunVFPoolMember(c kunlunCard, parent string, count int, inv kunlunInventory) (bool, error) {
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
			if row.invalid != "" || !strings.EqualFold(row.Name, "P800 VF") || capacity != (96<<30)/int64(count) {
				return false, fmt.Errorf("invalid VF identity or capacity at %s on %s", slot, parent)
			}
			requests = append(requests, capacity>>20)
			if slot == c.BDF {
				found = true
			}
		}
	}
	if !found {
		return false, fmt.Errorf("VF %s missing from parent %s virtfn links", c.BDF, parent)
	}
	_, slots, err := kunlunvxpu.Pool(requests)
	if err != nil || slots != count {
		return false, fmt.Errorf("HAMi pool layout on %s disagrees with the %d configured VFs", parent, count)
	}
	return true, nil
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
