package computecontainer

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestTheFormatOfANewVolume(t *testing.T) {
	yes, no := true, false
	const gib = int64(1) << 30
	const disk, directory = proto.ComputeContainerVolumeDisk, proto.ComputeContainerVolumeDirectory
	for name, c := range map[string]struct {
		asked *bool
		usual bool
		limit int64
		want  string // "" is refused
	}{
		"the site's way":              {nil, true, gib, disk},
		"the site's other way":        {nil, false, gib, directory},
		"asked for":                   {&yes, false, gib, disk},
		"asked not to":                {&no, true, gib, directory},
		"no limit to hold":            {nil, true, 0, directory},
		"a hard limit without one":    {&yes, true, 0, ""},
		"too small for a disk":        {nil, true, gib - 1, ""},
		"small, but not held to it":   {&no, true, 1, directory},
		"no limit, and none asked of": {&no, false, 0, directory},
	} {
		if got, err := volumeFormat(c.asked, c.usual, c.limit); got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
}

func TestWhatHoldsAVolume(t *testing.T) {
	for name, c := range map[string]struct {
		v     ccrow.Volume
		holds bool
		least int64
	}{
		"a disk no node had yet":     {ccrow.Volume{Format: proto.ComputeContainerVolumeDisk, LimitBytes: 5}, true, 5},
		"a directory":                {ccrow.Volume{Format: proto.ComputeContainerVolumeDirectory, LimitBytes: 5}, false, 0},
		"a directory with its quota": {ccrow.Volume{Format: proto.ComputeContainerVolumeDirectory, LimitBytes: 5, Enforced: true}, true, 0},
	} {
		if c.v.HoldsLimit() != c.holds || c.v.MinLimitBytes() != c.least {
			t.Errorf("%s: %v %d", name, c.v.HoldsLimit(), c.v.MinLimitBytes())
		}
	}
}
