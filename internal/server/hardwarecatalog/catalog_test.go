package hardwarecatalog

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
)

func TestCatalogUsesTwoLevelNVIDIAClassification(t *testing.T) {
	want := map[string]struct {
		cc       float64
		category string
		arch     string
	}{
		"NVIDIA B300":          {10.3, CategoryDataCenter, "Blackwell"},
		"NVIDIA H100":          {9.0, CategoryDataCenter, "Hopper"},
		"NVIDIA RTX Spark N1X": {12.1, CategoryWorkstation, "Blackwell"},
		"GeForce RTX 4090":     {8.9, CategoryWorkstation, "Ada"},
		"GeForce RTX 2080 Ti":  {7.5, CategoryWorkstation, "Turing"},
		"NVIDIA V100":          {7.0, CategoryDataCenter, "Volta"},
	}
	for _, gpu := range List() {
		expected, exists := want[gpu.Name]
		if !exists {
			continue
		}
		if gpu.Vendor != "nvidia" || gpu.CC != expected.cc || gpu.Category != expected.category || gpu.Architecture != expected.arch {
			t.Fatalf("%s = %+v, want %+v", gpu.Name, gpu, expected)
		}
		delete(want, gpu.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing NVIDIA entries: %+v", want)
	}
}

func TestCatalogIncludesLockedDomesticChoices(t *testing.T) {
	want := map[string]string{
		"Ascend 310P": "ascend", "Ascend 910B": "ascend", "Ascend 910C": "ascend", "Ascend 950PR": "ascend", "Ascend 950DT": "ascend",
		"Hygon K100": "hygon", "Hygon K500": "hygon", "Hygon BW1000": "hygon", "Hygon BW1100": "hygon",
		"PPU ZW810E": "ppu", "PPU M890": "ppu",
	}
	for _, gpu := range List() {
		vendor, exists := want[gpu.Name]
		if !exists {
			continue
		}
		if gpu.Vendor != vendor || gpu.Category != CategoryDomestic || gpu.CC != 0 {
			t.Fatalf("%s = %+v", gpu.Name, gpu)
		}
		delete(want, gpu.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing domestic entries: %+v", want)
	}
}

func TestListReturnsCopy(t *testing.T) {
	first := List()
	first[0].Name = "mutated"
	if List()[0].Name == "mutated" {
		t.Fatal("catalog was mutated through List")
	}
}

// The static catalog is only useful for hypothetical planning if the vendor it
// names is the same word a real node reports for the same card.
func TestCatalogVendorsAreKnownAcceleratorVendors(t *testing.T) {
	known := make(map[string]struct{}, len(accelerator.KnownVendors()))
	for _, vendor := range accelerator.KnownVendors() {
		known[vendor] = struct{}{}
	}
	seen := map[string]struct{}{}
	for _, gpu := range List() {
		if _, ok := known[gpu.Vendor]; !ok {
			t.Errorf("catalog GPU %q has vendor %q, which is not in accelerator.KnownVendors() %v", gpu.Name, gpu.Vendor, accelerator.KnownVendors())
		}
		if got := accelerator.NormalizeVendor(gpu.Vendor); got != gpu.Vendor {
			t.Errorf("accelerator.NormalizeVendor(%q) = %q; a catalog vendor must be canonical", gpu.Vendor, got)
		}
		seen[gpu.Vendor] = struct{}{}
	}
	if len(seen) == 0 {
		t.Fatal("catalog is empty; the subset assertion would be vacuous")
	}
}

func TestCatalogIncludesAMDWithoutNVIDIAComputeCapability(t *testing.T) {
	want := map[string]string{"AMD Instinct MI300X": CategoryDataCenter, "AMD Radeon 8060S (AMD395)": CategoryWorkstation}
	for _, gpu := range List() {
		category, ok := want[gpu.Name]
		if !ok {
			continue
		}
		if gpu.Vendor != accelerator.VendorAMD || gpu.CC != 0 || gpu.Category != category || gpu.Architecture == "" {
			t.Fatalf("AMD choice = %+v", gpu)
		}
		delete(want, gpu.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing AMD choices: %v", want)
	}
}

func TestKunlunCatalogArchitecture(t *testing.T) {
	for _, gpu := range List() {
		if gpu.Name == "Kunlunxin P800 PCIe" {
			if gpu.Architecture != "KL3" {
				t.Fatalf("architecture = %q", gpu.Architecture)
			}
			return
		}
	}
	t.Fatal("Kunlunxin P800 PCIe missing")
}

func TestCatalogIncludesExpandedMainstreamAndDomesticModels(t *testing.T) {
	want := map[string]struct {
		vendor string
		cc     float64
		archID string
	}{
		"NVIDIA H20":          {vendor: accelerator.VendorNVIDIA, cc: 9.0},
		"NVIDIA H20-3e":       {vendor: accelerator.VendorNVIDIA, cc: 9.0},
		"NVIDIA H800":         {vendor: accelerator.VendorNVIDIA, cc: 9.0},
		"NVIDIA A800":         {vendor: accelerator.VendorNVIDIA, cc: 8.0},
		"NVIDIA L20":          {vendor: accelerator.VendorNVIDIA, cc: 8.9},
		"NVIDIA L20X":         {vendor: accelerator.VendorNVIDIA, cc: 8.9},
		"NVIDIA RTX 6000D":    {vendor: accelerator.VendorNVIDIA, cc: 12.0},
		"GeForce RTX 5090D":   {vendor: accelerator.VendorNVIDIA, cc: 12.0},
		"GeForce RTX 4090D":   {vendor: accelerator.VendorNVIDIA, cc: 8.9},
		"PPU M890P":           {vendor: accelerator.VendorPPU},
		"Hygon K100_AI":       {vendor: accelerator.VendorHygon},
		"Hygon BW100":         {vendor: accelerator.VendorHygon},
		"Hygon BW105":         {vendor: accelerator.VendorHygon},
		"Hygon Z100":          {vendor: accelerator.VendorHygon},
		"AMD Instinct MI325X": {vendor: accelerator.VendorAMD, archID: "gfx942"},
		"AMD Instinct MI350X": {vendor: accelerator.VendorAMD, archID: "gfx950"},
		"AMD Instinct MI355X": {vendor: accelerator.VendorAMD, archID: "gfx950"},
	}
	seenKeys := map[string]string{}
	for _, gpu := range List() {
		if gpu.Key == "" || strings.ContainsAny(gpu.Key, "\x00:") || !strings.HasPrefix(gpu.Key, "v1~") {
			t.Fatalf("invalid catalog key for %s: %q", gpu.Name, gpu.Key)
		}
		if prev, dup := seenKeys[gpu.Key]; dup {
			t.Fatalf("duplicate catalog key %q shared by %q and %q", gpu.Key, prev, gpu.Name)
		}
		seenKeys[gpu.Key] = gpu.Name
		if exp, ok := want[gpu.Name]; ok {
			if gpu.Vendor != exp.vendor || gpu.CC != exp.cc || gpu.ArchID != exp.archID {
				t.Fatalf("%s = %+v, want %+v", gpu.Name, gpu, exp)
			}
			delete(want, gpu.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing expanded catalog entries: %+v", want)
	}
}

func TestChipKeyCanonicalizationAndURLSafety(t *testing.T) {
	if a, b := ChipKey("nvidia", "NVIDIA H100", "9", ""), ChipKey("NVIDIA", "H100", "9.0", ""); a != b {
		t.Fatalf("ChipKey drifted between equivalent inputs: %q != %q", a, b)
	}
	if a, b := ChipKey("hygon", "Hygon K100", "", ""), ChipKey("hygon", "K100", "", ""); a != b {
		t.Fatalf("ChipKey drifted across Hygon prefix: %q != %q", a, b)
	}
	key := ChipKey("nvidia", "NVIDIA H20-3e", "9.0", "")
	if strings.ContainsAny(key, "\x00:") || !strings.HasPrefix(key, "v1~nvidia~") {
		t.Fatalf("key is not URL-safe v1~ format: %q", key)
	}
}

func TestLookupByNameOrAliasAndVendorHintNeverGuessNVIDIA(t *testing.T) {
	cases := map[string]struct {
		vendor string
		name   string
	}{
		"H20":             {accelerator.VendorNVIDIA, "NVIDIA H20"},
		"M890":            {accelerator.VendorPPU, "PPU M890"},
		"M890P":           {accelerator.VendorPPU, "PPU M890P"},
		"P800":            {accelerator.VendorKunlunxin, "Kunlunxin P800 PCIe"},
		"Ascend910B":      {accelerator.VendorAscend, "Ascend 910B"},
		"K100AI":          {accelerator.VendorHygon, "Hygon K100_AI"},
		"MI325X":          {accelerator.VendorAMD, "AMD Instinct MI325X"},
		"NVIDIA RTX 4090": {accelerator.VendorNVIDIA, "GeForce RTX 4090"},
		"Radeon 8060S":    {accelerator.VendorAMD, "AMD Radeon 8060S (AMD395)"},
	}
	for query, want := range cases {
		got, ok := LookupByNameOrAlias(query)
		if !ok || got.Vendor != want.vendor || got.Name != want.name {
			t.Fatalf("LookupByNameOrAlias(%q) = (%+v, %v), want %+v", query, got, ok, want)
		}
	}
	if got := SuggestVendorHint("FutureX-999"); got != "" {
		t.Fatalf("SuggestVendorHint must not guess a vendor for unknown models, got %q", got)
	}
	if got := SuggestVendorHint("H800D"); got != accelerator.VendorNVIDIA {
		t.Fatalf("SuggestVendorHint(H800D) = %q, want nvidia", got)
	}
}

func TestVendorProfilesRequireExtraFactsForNVIDIAAndAMD(t *testing.T) {
	profiles := VendorProfiles()
	byVendor := map[string]VendorProfile{}
	for _, p := range profiles {
		byVendor[p.Vendor] = p
	}
	nv := byVendor[accelerator.VendorNVIDIA]
	if nv.ExtraField != "cc" || !nv.ExtraRequired || !nv.AllowManualExtra {
		t.Fatalf("unexpected NVIDIA profile: %+v", nv)
	}
	wantBlackwell := map[string]bool{"10.3": false, "10": false, "12": false, "12.1": false}
	for _, preset := range nv.Presets {
		if _, ok := wantBlackwell[preset.Value]; ok {
			wantBlackwell[preset.Value] = true
		}
	}
	for cc, seen := range wantBlackwell {
		if !seen {
			t.Fatalf("missing Blackwell CC tier %q in NVIDIA presets", cc)
		}
	}
	amd := byVendor[accelerator.VendorAMD]
	if amd.ExtraField != "arch_id" || !amd.ExtraRequired || !amd.AllowManualExtra {
		t.Fatalf("unexpected AMD profile: %+v", amd)
	}
	if byVendor[accelerator.VendorHygon].ExtraField != "" || byVendor[accelerator.VendorPPU].ExtraField != "" {
		t.Fatalf("domestic vendors should not require extra fields")
	}
}
