package docker

import (
	"net"
	"testing"
)

// LocalSocket is the exported face of the same resolution: apps decide on a
// sandbox endpoint with it, so a remote daemon must never count as local.
func TestLocalSocketMatchesLocalDockerHost(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "remote")
	if _, ok := LocalSocket(); ok {
		t.Fatal("a non-default docker context counted as a local socket")
	}
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "ssh://user@host")
	if _, ok := LocalSocket(); ok {
		t.Fatal("an ssh docker host counted as a local socket")
	}
	sock := shortUnixSocketPath(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	if path, ok := LocalSocket(); !ok || path != sock {
		t.Fatalf("LocalSocket = %q,%t, want %q", path, ok, sock)
	}
}

func TestParseWorkloadInspectionReadsLabels(t *testing.T) {
	got, err := parseWorkloadInspection([]byte(`{"Id":"id","Image":"sha256:x","Config":{"Labels":{"ai.gpuworks.app-generation":"3"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Labels["ai.gpuworks.app-generation"] != "3" {
		t.Fatalf("labels = %v", got.Labels)
	}
	got, err = parseWorkloadInspection([]byte(`{"Id":"id","Image":"sha256:x","Config":{"Labels":null}}`))
	if err != nil || got.Labels != nil {
		t.Fatalf("null labels = %v, %v", got.Labels, err)
	}
}
