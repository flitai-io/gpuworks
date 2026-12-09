package kunlunvxpu

import "testing"

func TestHAMiPool(t *testing.T) {
	for _, tc := range []struct {
		requests []int64
		want     int64
		slots    int
	}{
		{[]int64{1, 16000, 24576, 24576}, 24576, 4},
		{[]int64{24577, 49152}, 49152, 2},
		{[]int64{24576, 49152}, 0, 0},
		{[]int64{1, 1, 1, 1, 1}, 0, 0},
		{[]int64{24577, 24577, 24577}, 0, 0},
		{[]int64{0}, 0, 0}, {[]int64{-1}, 0, 0},
		{[]int64{49153}, 0, 0}, {nil, 0, 0},
	} {
		got, slots, err := Pool(tc.requests)
		if (err == nil) != (tc.want != 0) || got != tc.want || slots != tc.slots {
			t.Errorf("Pool(%v) = %d/%d, %v", tc.requests, got, slots, err)
		}
	}
}
