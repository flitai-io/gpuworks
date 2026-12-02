package appspec

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

// appspec is a leaf: what it must agree on with the platform it holds as
// copies, which these tests keep equal to the originals.
func TestLeafCopiesMatchThePlatform(t *testing.T) {
	if !slices.Equal(CheckStatuses, proto.CheckStatuses) {
		t.Fatalf("CheckStatuses = %v, proto.CheckStatuses = %v", CheckStatuses, proto.CheckStatuses)
	}
	for _, v := range accelerator.KnownVendors() {
		if !vendorNameRE.MatchString(v) {
			t.Fatalf("vendor %q is not a vendor name to the format", v)
		}
	}
}
