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

// The lists are what nerdctl 1.7.6 and 2.4.2 printed on real nodes.
func TestCNIConfigFileIsWhereNerdctlListsIt(t *testing.T) {
	const network = "gpuworks-compute-containers"
	for name, c := range map[string]struct{ list, want string }{
		"1.7.6": {`NETWORK ID      NAME                           FILE
                multus-cni-network             /etc/cni/net.d/00-multus.conf
17f29b073143    bridge                         /etc/cni/net.d/nerdctl-bridge.conflist
53692043cfa7    gpuworks-compute-containers    /etc/cni/net.d/nerdctl-gpuworks-compute-containers.conflist
                host
`, "/etc/cni/net.d/nerdctl-gpuworks-compute-containers.conflist"},
		"2.4.2": {`NETWORK ID      NAME                           FILE
17f29b073143    bridge                         /etc/cni/net.d/nerdctl-bridge.conflist
53692043cfa7    gpuworks-compute-containers    /etc/cni/net.d/gpuworks/nerdctl-gpuworks-compute-containers.conflist
                none
`, "/etc/cni/net.d/gpuworks/nerdctl-gpuworks-compute-containers.conflist"},
		"absent": {"NETWORK ID      NAME      FILE\n                host      \n", ""},
	} {
		installFakeNerdctl(t, "[ \"$*\" = '-n "+Namespace+" network ls' ] || exit 9\ncat <<'X'\n"+c.list+"X")
		if got, err := New().CNIConfigFile(t.Context(), network); got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%s: file = %q, %v", name, got, err)
		}
	}
	installFakeNerdctl(t, "echo 'permission denied' >&2; exit 1")
	if got, err := New().CNIConfigFile(t.Context(), network); err == nil {
		t.Errorf("a failed list gave %q", got)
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
