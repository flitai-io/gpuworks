package runtime

import "testing"

func TestParseStatsLine(t *testing.T) {
	for _, c := range []struct {
		line string
		cpu  float64
		mem  int64
	}{
		{"12.50%|1.5GiB / 31.2GiB", 12.5, 1.5 * (1 << 30)},
		{"0.00%|0B / 0B", 0, 0},
		{"203.4%|512MiB / 2GiB", 203.4, 512 << 20},
		{"1.0%|1.5MB / 1GB", 1, 1500000},
		{"3%|12kB / 1GB", 3, 12000},
	} {
		cpu, mem, err := ParseStatsLine(c.line)
		if err != nil || cpu != c.cpu || mem != c.mem {
			t.Fatalf("%q = %v %d %v", c.line, cpu, mem, err)
		}
	}
	for _, bad := range []string{"", "12%", "x%|1B / 1B", "1%|lots / 1B", "--|-- / --"} {
		if _, _, err := ParseStatsLine(bad); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
}
