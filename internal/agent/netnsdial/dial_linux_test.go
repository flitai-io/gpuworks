//go:build linux

package netnsdial

import (
	"errors"
	"os"
	"testing"
)

// A refusing verify stops before anything enters the namespace, so this needs
// no privilege.
func TestARefusedVerifyOrAMissingProcessIsAGoneTarget(t *testing.T) {
	refused := errors.New("not the container's any more")
	_, err := Dial(t.Context(), os.Getpid(), 1, func() error { return refused })
	if !errors.Is(err, ErrTargetGone) || !errors.Is(err, refused) {
		t.Fatalf("refused verify = %v", err)
	}
	asked := false
	_, err = Dial(t.Context(), 1<<30, 1, func() error { asked = true; return nil })
	if !errors.Is(err, ErrTargetGone) || asked {
		t.Fatalf("missing process = %v, verified %t", err, asked)
	}
	if _, err := Dial(t.Context(), os.Getpid(), 1, nil); err == nil {
		t.Fatal("dialled without a verify")
	}
}
