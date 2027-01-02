package webterm

import (
	"errors"
	"slices"
	"testing"
)

func TestNormalizeCIDRs(t *testing.T) {
	got, err := NormalizeCIDRs([]string{" 10.0.0.5/24 ", "192.168.1.10", "10.0.0.99/24", "::ffff:192.168.1.10", "2001:db8::1/64"})
	if err != nil {
		t.Fatalf("NormalizeCIDRs: %v", err)
	}
	want := []string{"10.0.0.0/24", "192.168.1.10/32", "2001:db8::/64"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	if got, err := NormalizeCIDRs(nil); err != nil || got != nil {
		t.Fatalf("nil = %v, %v", got, err)
	}
	if got, err := NormalizeCIDRs([]string{}); err != nil || got != nil {
		t.Fatalf("empty = %v, %v", got, err)
	}

	for _, bad := range []string{"", "   ", "not-an-ip", "10.0.0.1/33", "10.0.0.1:8080", "fe80::1%eth0", "example.com", "::ffff:10.0.0.1/64"} {
		_, err := NormalizeCIDRs([]string{bad})
		var ce *CIDRError
		if !errors.As(err, &ce) || ce.Entry != bad || ce.Max != 0 {
			t.Errorf("bad %q: err=%v, want CIDRError{Entry:%q}", bad, err, bad)
		}
	}

	tooMany := make([]string, MaxAllowedCIDRs+1)
	for i := range tooMany {
		tooMany[i] = "10.0.0.1/32"
	}
	_, err = NormalizeCIDRs(tooMany)
	var ce *CIDRError
	if !errors.As(err, &ce) || ce.Max != MaxAllowedCIDRs {
		t.Fatalf("too many: err=%v, want CIDRError{Max:%d}", err, MaxAllowedCIDRs)
	}
}

func TestCIDRAllowsIP(t *testing.T) {
	if !CIDRAllowsIP(nil, "unknown") {
		t.Fatal("empty allowlist must allow any IP")
	}
	cidrs := []string{"10.10.0.0/16", "2001:db8:abcd::/48", "192.0.2.5/32"}
	for _, tc := range []struct {
		ip   string
		want bool
	}{
		{"10.10.1.2", true},
		{"::ffff:10.10.1.2", true},
		{"10.10.1.2:44321", true},
		{"192.0.2.5", true},
		{"2001:db8:abcd::1", true},
		{"10.11.0.1", false},
		{"192.0.2.6", false},
		{"2001:db8:abce::1", false},
		{"unknown", false},
		{"", false},
		{"not-an-ip", false},
	} {
		if got := CIDRAllowsIP(cidrs, tc.ip); got != tc.want {
			t.Errorf("CIDRAllowsIP(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestCIDRsLoosened(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prev, next []string
		want       bool
	}{
		{"unrestricted to restricted", nil, []string{"10.0.0.0/8"}, false},
		{"unrestricted to unrestricted", nil, nil, false},
		{"restricted to unrestricted", []string{"10.0.0.0/8"}, nil, true},
		{"narrowing subnet", []string{"10.0.0.0/8"}, []string{"10.1.0.0/16"}, false},
		{"widening subnet", []string{"10.1.0.0/16"}, []string{"10.0.0.0/8"}, true},
		{"adding sibling subnet", []string{"10.1.0.0/16"}, []string{"10.1.0.0/16", "10.2.0.0/16"}, true},
		{"adjacent halves merged into parent", []string{"10.0.0.0/25", "10.0.0.128/25"}, []string{"10.0.0.0/24"}, false},
		{"parent split into halves", []string{"10.0.0.0/24"}, []string{"10.0.0.0/25", "10.0.0.128/25"}, false},
		{"ipv6 added to ipv4 only", []string{"10.0.0.0/8"}, []string{"10.0.0.0/8", "2001:db8::/32"}, true},
		{"ipv6 narrowed", []string{"2001:db8::/32"}, []string{"2001:db8:1::/48"}, false},
		{"ipv6 widened", []string{"2001:db8:1::/48"}, []string{"2001:db8::/32"}, true},
		{"all-v4 covers any v4", []string{"0.0.0.0/0"}, []string{"10.0.0.0/8"}, false},
		{"all-v6 covers any v6", []string{"::/0"}, []string{"fe80::/10"}, false},
		{"all-v4 does not cover v6", []string{"0.0.0.0/0"}, []string{"::/0"}, true},
		{"all-v6 does not cover v4", []string{"::/0"}, []string{"0.0.0.0/0"}, true},
		{"ipv6 64-bit word-boundary halves cover parent", []string{"2001:db8:0:0::/64", "2001:db8:0:1::/64"}, []string{"2001:db8::/63"}, false},
		{"ipv6 max address saturation", []string{"ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"}, []string{"ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"}, false},
		{"ipv6 max address widened", []string{"ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128"}, []string{"ffff:ffff:ffff:ffff:ffff:ffff:ffff:fffe/127"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CIDRsLoosened(tc.prev, tc.next); got != tc.want {
				t.Fatalf("CIDRsLoosened(%v, %v) = %v, want %v", tc.prev, tc.next, got, tc.want)
			}
		})
	}
}
