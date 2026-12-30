package accelerator

import "testing"

func TestMarsVendorIdentityAndInference(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"mars", VendorMars},
		{"Mars", VendorMars},
		{"mars x203", VendorMars},
		{"hpcc", VendorMars},
		{"HPCC 3.8.2.5", VendorMars},
		{"marshal", ""},
		{"hpcc-other", ""},
	} {
		if got := NormalizeVendor(tc.raw); got != tc.want {
			t.Errorf("NormalizeVendor(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	for _, tc := range []struct {
		vendor, name, arch, cc, fw string
		want                       string
	}{
		{"", "Mars X203", "", "", "", VendorMars},
		{"", "X203", "", "", "", VendorMars},
		{"", "X203 64GB", "", "", "", VendorMars},
		{"", "X203", "x203", "", "hpcc", VendorMars},
		{"", "HPCC", "", "", "", VendorMars},
		{"", "", "", "", "hpcc", VendorMars},
		{"mars", "Unknown", "", "", "", VendorMars},
		// Negative regressions: must not hijack AMD "Mars" codenames or substring collisions.
		{"", "AMD Radeon HD 8750M (Mars)", "", "", "", VendorAMD},
		{"", "AMD Mars [Radeon R7 M370]", "", "", "", VendorAMD},
		{"", "NVIDIA RTX2030", "", "", "", VendorNVIDIA},
		{"", "marshal", "", "", "", VendorNVIDIA},
		{"", "hpcc-other", "", "", "", VendorNVIDIA},
	} {
		if got := GPUVendor(tc.vendor, tc.name, tc.arch, tc.cc, tc.fw); got != tc.want {
			t.Errorf("GPUVendor(%q, %q, %q, %q, %q) = %q, want %q", tc.vendor, tc.name, tc.arch, tc.cc, tc.fw, got, tc.want)
		}
	}

	if got := marsFamily("X203"); got != "x203" {
		t.Errorf("marsFamily(X203) = %q, want x203", got)
	}
	if got := marsFamily("x-203"); got != "x203" {
		t.Errorf("marsFamily(x-203) = %q, want x203", got)
	}
	if got := marsFamily("other"); got != "" {
		t.Errorf("marsFamily(other) = %q, want empty", got)
	}

	if !IsVendorAcceleratorDriver(0x2020, "mars") || !IsVendorAcceleratorDriver(0x2020, "MARS") {
		t.Error("expected PCI vendor 0x2020 with mars/MARS driver to be recognized")
	}
	if IsVendorAcceleratorDriver(0x2020, "nvidia") {
		t.Error("unexpected match for unrelated driver on PCI vendor 0x2020")
	}
	foundModel := false
	for _, m := range PCIModels() {
		if m.Vendor == 0x2020 && m.Device == 0x7800 && m.Name == "X203" {
			foundModel = true
		}
	}
	if !foundModel {
		t.Errorf("PCIModels() missing Mars 0x7800 -> X203")
	}
}
