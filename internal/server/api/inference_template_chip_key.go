package api

import (
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

func chipCapabilityText(cc float64) string {
	if cc <= 0 {
		return ""
	}
	return strconv.FormatFloat(cc, 'f', -1, 64)
}

// templateChipKey matches the catalog entry to the corresponding detected GPU
// using the same model-name normalization as stored inventory.
func templateChipKey(vendor, name, cc, archID string) string {
	cc = strings.TrimSpace(cc)
	if value, err := strconv.ParseFloat(cc, 64); err == nil && value > 0 {
		cc = chipCapabilityText(value)
	}
	return strings.Join([]string{
		accelerator.NormalizeVendor(vendor),
		accelerator.NormalizeGPUName(name),
		cc,
		strings.ToLower(strings.TrimSpace(archID)),
	}, "\x00")
}

func detectedTemplateChip(vendor, name, cc, archID string) dto.DetectedTemplateChip {
	return dto.DetectedTemplateChip{
		Key: templateChipKey(vendor, name, cc, archID), Vendor: vendor, Name: name, CC: cc, ArchID: archID,
	}
}
