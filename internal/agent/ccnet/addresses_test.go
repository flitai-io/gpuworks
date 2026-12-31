package ccnet

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestAddressesAreThoseOfTheRunningContainers(t *testing.T) {
	var output string
	var failed error
	run := func(_ context.Context, _, name string, args ...string) (string, error) {
		if line := name + " " + strings.Join(args, " "); !strings.HasPrefix(line, "docker inspect --format ") || !strings.HasSuffix(line, " a b c") {
			t.Errorf("ran %s", line)
		}
		return output, failed
	}
	addresses := func() (map[string]netip.Addr, error) {
		return Addresses(t.Context(), run, "docker", []string{"a", "b", "c"})
	}
	output, failed = "/a true 100.96.0.5 \n/b false  \nError: No such object: c\n", errors.New("exit status 1")
	if got, err := addresses(); err != nil || len(got) != 1 || got["a"] != netip.MustParseAddr("100.96.0.5") {
		t.Errorf("addresses = %v, %v", got, err)
	}
	output, failed = "a true 100.96.0.5 \nb true  \n", nil
	if got, err := addresses(); err == nil || !strings.Contains(err.Error(), "container b") || len(got) != 1 {
		t.Errorf("one without an address: %v, %v", got, err)
	}
	for _, out := range []string{"", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock."} {
		output, failed = out, errors.New("exit status 1")
		if _, err := addresses(); err == nil {
			t.Errorf("%q is taken for no running container", out)
		}
	}
}
