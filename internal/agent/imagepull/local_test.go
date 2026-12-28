package imagepull

import (
	"context"
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

type localDriver struct {
	runtime.Driver
	held map[string]bool
	fail map[string]error
}

func (d localDriver) ImageExists(_ context.Context, ref string) (bool, error) {
	return d.held[ref], d.fail[ref]
}

func TestFirstLocal(t *testing.T) {
	busy := errors.New("daemon busy")
	d := localDriver{held: map[string]bool{"b": true, "c": true}, fail: map[string]error{"x": busy}}
	for _, tc := range []struct {
		refs  []string
		ref   string
		found bool
		err   error
	}{
		{[]string{"a", "b", "c"}, "b", true, nil},
		{[]string{"x", "c"}, "c", true, nil}, // a check that fails hides nothing
		{[]string{"a", "x"}, "", false, busy},
		{nil, "", false, nil},
	} {
		if ref, found, err := FirstLocal(context.Background(), d, tc.refs); ref != tc.ref || found != tc.found || !errors.Is(err, tc.err) {
			t.Errorf("%v: %q %v %v", tc.refs, ref, found, err)
		}
	}
}
