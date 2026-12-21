package accelerator

import "strings"

// Android reports one shared-memory SoC. The GPU and DSP do not own two
// separate pools of memory. No Linux container runtime can grant this device.
var qualcommVendor = vendorSpec{
	id:         VendorQualcomm,
	brand:      "Qualcomm",
	frameworks: []string{"hexagon"},
	named: either(exactly("qualcomm", "qti", "hexagon"), func(v string) bool {
		return strings.HasPrefix(v, "qualcomm ") || strings.HasPrefix(v, "adreno ") ||
			strings.HasPrefix(v, "snapdragon ") || strings.HasPrefix(v, "hexagon ")
	}),
	precedence:         100,
	namePrefixes:       []string{"qualcomm"},
	templateMatchField: "arch_id",
	arch: func(id, _ string) Arch {
		if chip, ok := QualcommChip(id); ok {
			return Arch{ID: chip.ID, Family: chip.Family}
		}
		return Arch{ID: id}
	},
	ownCatalogImage: true,
	unifiedMemory:   true,
	hostOS:          "android", hostArch: "arm64",
}

// SM8850 was observed on CPH2841 on 2026-12-17. Android's SurfaceFlinger
// reported Adreno (TM) 840 and the Hexagon backend selected v81.
type QualcommSoC struct{ ID, Name, Family string }

func QualcommChip(soc string) (QualcommSoC, bool) {
	if strings.EqualFold(strings.TrimSpace(soc), "SM8850") {
		return QualcommSoC{"SM8850", "SM8850 · Adreno 840 + Hexagon v81", "hexagon-v81"}, true
	}
	return QualcommSoC{}, false
}
