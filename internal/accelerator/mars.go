package accelerator

import "strings"

// marsVendor is Mars (HPCC / ht-smi). The X203 PCI identity was observed as
// 2020:7800, class 0x038000, bound to the MARS driver, on a Phytium S5000C-E
// linux/arm64 host in December 2026.
var marsVendor = vendorSpec{
	id:         VendorMars,
	brand:      "Mars",
	frameworks: []string{"hpcc"},
	named: func(v string) bool {
		return v == "mars" || strings.HasPrefix(v, "mars ") || v == "hpcc" || strings.HasPrefix(v, "hpcc ")
	},
	precedence:   24,
	namePrefixes: []string{"mars"},
	domestic:     true,

	tool:           "ht-smi",
	detectCommand:  "ht-smi",
	controlDevices: []string{"/dev/htcd"},
	pciID:          0x2020,
	pci:            &pciVendor{classes: []uint32{0x0380}, drivers: []string{"mars", "MARS"}},
	pciModels: []PCIModel{
		{Device: 0x7800, Name: "X203", Provenance: "ht-smi 3.100.0 and sysfs on a Mars X203 linux/arm64 host, December 2026: 0001:05:00.0 reports 2020:7800 class 0x038000 bound to MARS"},
	},
	arch: func(archID, _ string) Arch { return Arch{ID: archID, Family: marsFamily(archID)} },

	// Verified on a Mars X203 linux/arm64 host (Kylin V11, kernel 4.19.90,
	// 64 KiB pages) on 2026-12-30: a runveil (PRoot) container bound only
	// /dev/htcd and the card's DRM render node completed PyTorch FP16 compute
	// and vllm-mars OpenAI /v1/chat/completions inference.
	runtimes:        []string{RuntimeUdocker},
	hostOS:          "linux",
	hostArch:        "arm64",
	explicitDevices: true,
	runtimeEnv:      []RuntimeEnv{{Key: "HPCC_VISIBLE_DEVICES", Class: RuntimeEnvCardSelection}},

	ownCatalogImage: true,

	cardChecks: true,
	healthGuide: func(card HealthCard, _ string, _ []HealthField) (HealthGuide, bool) {
		if card.Code != HealthCLIUnanswered && card.Code != HealthVendorFault {
			return HealthGuide{}, false
		}
		return HealthGuide{Recheck: "ht-smi -L"}, true
	},
}

func marsFamily(archID string) string {
	id := strings.ToUpper(strings.NewReplacer("_", "", "-", "", " ", "").Replace(archID))
	if strings.HasPrefix(id, "X") && len(id) > 1 {
		return strings.ToLower(id)
	}
	return ""
}
