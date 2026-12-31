package computecontainer

import "testing"

func TestAVolumeIsRecordedWhenItsSizeSaysSomethingNew(t *testing.T) {
	const mib, gib = int64(1) << 20, int64(1) << 30
	for _, c := range []struct {
		name     string
		from, to int64
		want     bool
	}{
		{"the first files", 0, 20 * mib, true},
		{"a few blocks", 0, 4096, false},
		{"emptied", 20 * mib, 0, true},
		{"unchanged", gib, gib, false},
		{"under a hundredth", 100 * gib, 100*gib + 500*mib, false},
		{"a hundredth", 100 * gib, 101 * gib, true},
	} {
		if got := grew(c.from, c.to); got != c.want {
			t.Errorf("%s: %d to %d recorded = %v", c.name, c.from, c.to, got)
		}
	}
}
