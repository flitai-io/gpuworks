package nerdctl

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestComputeContainerCommandsUseTheNamespace(t *testing.T) {
	installFakeNerdctl(t, "[ \"$1 $2\" = '-n "+Namespace+"' ] || exit 9\ncase \"$*\" in "+
		"*'{{.State.Running}}|{{.State.Pid}}'*) echo 'true|77';; "+
		"*' start gone') echo 'no such container' >&2; exit 1;; esac")
	d, ctx := New(), context.Background()
	if pid, err := d.InitPID(ctx, "gwcc-a"); err != nil || pid != 77 {
		t.Fatalf("pid = %d, %v", pid, err)
	}
	if err := d.StartContainer(ctx, "gwcc-a"); err != nil {
		t.Fatal(err)
	}
	if err := d.StartContainer(ctx, "gone"); err == nil || !strings.Contains(err.Error(), "no such container") {
		t.Fatalf("start = %v", err)
	}
	if got := d.NetworkCommand(); !slices.Equal(got, []string{"nerdctl", "-n", Namespace}) {
		t.Fatalf("network command = %v", got)
	}
}

func TestImageSize(t *testing.T) {
	installFakeNerdctl(t, "case \"$*\" in *' good') echo 5668864;; *' junk') echo '<no value>';; *) echo 'no such image' >&2; exit 1;; esac")
	d, ctx := New(), context.Background()
	if n, err := d.ImageSize(ctx, "good"); err != nil || n != 5668864 {
		t.Fatalf("size = %d, %v", n, err)
	}
	for _, ref := range []string{"junk", "gone"} {
		if n, err := d.ImageSize(ctx, ref); err == nil {
			t.Errorf("%s: size %d", ref, n)
		}
	}
}
