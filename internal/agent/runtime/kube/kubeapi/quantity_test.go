package kubeapi

import (
	"math"
	"testing"
)

func TestParseQuantityInt64(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		// Plain integers
		{in: "0", want: 0},
		{in: "1", want: 1},
		{in: "+16", want: 16},
		{in: "-8", want: -8},
		{in: "46068", want: 46068},
		// Decimal SI suffixes (Kubernetes canonicalizes 1000 -> "1k", 4000 -> "4k", etc.)
		{in: "1k", want: 1000},
		{in: "4k", want: 4000},
		{in: "1.5k", want: 1500},
		{in: ".5k", want: 500},
		{in: "2M", want: 2_000_000},
		{in: "1G", want: 1_000_000_000},
		{in: "1T", want: 1_000_000_000_000},
		{in: "1P", want: 1_000_000_000_000_000},
		{in: "1E", want: 1_000_000_000_000_000_000},
		// Sub-unit SI suffixes (round up away from zero like k8s Quantity.Value)
		{in: "0m", want: 0},
		{in: "1000m", want: 1},
		{in: "500m", want: 1},
		{in: "1500m", want: 2},
		{in: "-500m", want: -1},
		{in: "-1500m", want: -2},
		{in: "1000000u", want: 1},
		{in: "1000000000n", want: 1},
		// Binary IEC suffixes
		{in: "1Ki", want: 1024},
		{in: "0.5Ki", want: 512},
		{in: "4Mi", want: 4 << 20},
		{in: "2Gi", want: 2 << 30},
		{in: "1Ti", want: 1 << 40},
		{in: "1Pi", want: 1 << 50},
		{in: "1Ei", want: 1 << 60},
		{in: "7Ei", want: 7 << 60},
		{in: "-8Ei", want: math.MinInt64},
		{in: "9223372036854775807", want: math.MaxInt64},
		{in: "-9223372036854775808", want: math.MinInt64},
		// Scientific notation
		{in: "4e3", want: 4000},
		{in: "4E3", want: 4000},
		{in: "1.5e3", want: 1500},
		{in: "1e+3", want: 1000},
		{in: "1000e-3", want: 1},
		// Whitespace trimming
		{in: " 4k ", want: 4000},
		// Invalid quantities
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: "abc", wantErr: true},
		{in: "1K", wantErr: true},   // uppercase K is not a valid K8s suffix
		{in: "1ki", wantErr: true},  // lowercase ki is not valid
		{in: "1k1", wantErr: true},  // trailing garbage
		{in: "1e3k", wantErr: true}, // exponent and suffix cannot be combined
		{in: ".", wantErr: true},
		{in: "+", wantErr: true},
		{in: "10E", wantErr: true}, // overflows int64
		{in: "8Ei", wantErr: true}, // overflows int64
		{in: "10Ei", wantErr: true},
		{in: "1e999999999", wantErr: true},  // unbounded positive exponent
		{in: "1e-999999999", wantErr: true}, // unbounded negative exponent
		{in: "99999999999999999999999999", wantErr: true},
	}

	for _, tc := range cases {
		got, err := ParseQuantityInt64(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseQuantityInt64(%q) = %d, nil; want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseQuantityInt64(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseQuantityInt64(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestParseQuantityIntAndPositive(t *testing.T) {
	n, err := ParseQuantityInt("4k")
	if err != nil || n != 4000 {
		t.Fatalf("ParseQuantityInt(4k) = (%d, %v), want (4000, nil)", n, err)
	}
	if !QuantityPositive("1k") || !QuantityPositive("500m") || !QuantityPositive("1") {
		t.Fatal("expected positive quantities to report true")
	}
	for _, nonPos := range []string{"", "0", "0m", "-1", "invalid"} {
		if QuantityPositive(nonPos) {
			t.Errorf("QuantityPositive(%q) = true, want false", nonPos)
		}
	}
	if math.MaxInt == math.MaxInt32 {
		if _, err := ParseQuantityInt("4Gi"); err == nil {
			t.Fatal("expected overflow error on 32-bit int")
		}
	}
}
