package computecontainer

import (
	"errors"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func reasonOf(t *testing.T, err error) string {
	t.Helper()
	var p *messages.ProductError
	if !errors.As(err, &p) {
		t.Fatalf("not a coded refusal: %v", err)
	}
	return p.Params()["reason"].(string)
}

func TestImageReferences(t *testing.T) {
	for in, out := range map[string]string{
		"ubuntu": "ubuntu:latest", " quay.io/a/b:1 ": "quay.io/a/b:1", "reg:5000/a/b": "reg:5000/a/b:latest",
		"a/b@sha256:0123": "a/b@sha256:0123",
	} {
		if got, err := image(in); err != nil || got != out {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "-v", "a b", "a//b", "a:", "a/", "--privileged", "a;b", "sha256:0123"} {
		if got, err := image(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestPorts(t *testing.T) {
	got, err := ports([]dto.ComputeContainerPortRequest{{Port: 8888}, {Port: 6006, Name: "tb", Visibility: "private"}, {Port: 9000, Protocol: "tcp"}})
	if err != nil || got[0].Visibility != "public" || got[0].Protocol != "http" || got[0].Name != "port-8888" || got[1].Visibility != "private" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, c := range []struct {
		list []dto.ComputeContainerPortRequest
		want string
	}{
		{[]dto.ComputeContainerPortRequest{{Port: 22}}, ReasonReserved},
		{[]dto.ComputeContainerPortRequest{{Port: 0}}, ReasonRange},
		{[]dto.ComputeContainerPortRequest{{Port: 70000}}, ReasonRange},
		{[]dto.ComputeContainerPortRequest{{Port: 80, Protocol: "udp"}}, ReasonFormat},
		{[]dto.ComputeContainerPortRequest{{Port: 80, Protocol: "tcp", Visibility: "private"}}, ReasonConflict},
		{[]dto.ComputeContainerPortRequest{{Port: 80}, {Port: 80, Name: "x"}}, ReasonDuplicate},
		{make([]dto.ComputeContainerPortRequest, ccrow.MaxPorts+1), ReasonTooMany},
	} {
		if _, err := ports(c.list); err == nil || reasonOf(t, err) != c.want {
			t.Errorf("%+v: %v, want %s", c.list, err, c.want)
		}
	}
}

func TestAPortIsNamedFreely(t *testing.T) {
	for name, want := range map[string]string{" TensorBoard ": "TensorBoard", "训练面板 2": "训练面板 2", "": "port-6006", strings.Repeat("板", 64): strings.Repeat("板", 64)} {
		if got, err := Port(dto.ComputeContainerPortRequest{Port: 6006, Name: name}); err != nil || got.Name != want {
			t.Errorf("%q: %q, %v", name, got.Name, err)
		}
	}
	for name, reason := range map[string]string{"a\nb": ReasonFormat, "\xff": ReasonFormat, "a\x00": ReasonFormat, strings.Repeat("a", 65): ReasonTooLong} {
		if _, err := Port(dto.ComputeContainerPortRequest{Port: 6006, Name: name}); err == nil || !strings.Contains(err.Error(), "ports.name is not valid ("+reason+")") {
			t.Errorf("%q: err = %v", name, err)
		}
	}
}

func TestWant(t *testing.T) {
	got, err := want(dto.ComputeContainerGPURequest{NodeUUID: "n", GPUIndexes: []int{3, 1}})
	if err != nil || got.Count != 2 || got.Indexes[0] != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err = want(dto.ComputeContainerGPURequest{Model: "H200"}); err != nil || got.Model != "" {
		t.Fatalf("no cards: %+v %v", got, err)
	}
	for _, g := range []dto.ComputeContainerGPURequest{
		{Count: 1}, {Count: -1, Model: "a"}, {Count: 65, Model: "a"}, {GPUIndexes: []int{0}},
		{NodeUUID: "n", GPUIndexes: []int{1, 1}}, {NodeUUID: "n", GPUIndexes: []int{-1}}, {NodeUUID: "n", GPUIndexes: []int{1}, Count: 2},
	} {
		if got, err := want(g); err == nil {
			t.Errorf("%+v accepted as %+v", g, got)
		}
	}
}

func TestEnvironmentKeepsThePlatformsNames(t *testing.T) {
	got, err := environment(map[string]string{"B": "2", "A": "1"})
	if err != nil || got[0].Name != "A" {
		t.Fatalf("%+v %v", got, err)
	}
	for _, env := range []map[string]string{{"GPUWORKS_X": ""}, {"gpuworks_x": ""}, {"1A": ""}, {"A": "\x00"}, {"A": strings.Repeat("x", maxEnvValueBytes+1)}} {
		if _, err := environment(env); err == nil {
			t.Errorf("%v accepted", env)
		}
	}
}

// Which devices a container gets is the platform's to say, not its
// environment's.
func TestEnvironmentHandsOutNoDevices(t *testing.T) {
	for _, name := range []string{"ASCEND_VISIBLE_DEVICES", "NVIDIA_VISIBLE_DEVICES", "NVIDIA_MOFED", "AMD_VISIBLE_DEVICES", "ASCEND_RUNTIME_OPTIONS", "GPUWORKS_X"} {
		if _, err := environment(map[string]string{name: "all"}); err == nil || reasonOf(t, err) != ReasonReserved {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := environment(map[string]string{"HF_HOME": "/workspace/hf"}); err != nil || len(got) != 1 {
		t.Errorf("an ordinary variable: %v %v", got, err)
	}
}

func TestAPortPasswordGoesWithItsVisibility(t *testing.T) {
	ask := func(protocol, visibility, password string) (ccrow.Port, error) {
		return Port(dto.ComputeContainerPortRequest{Port: 7860, Protocol: protocol, Visibility: visibility, Password: password})
	}
	got, err := ask("", ccrow.VisibilityPassword, "open sesame")
	if err != nil || !auth.VerifyPassword("open sesame", got.PasswordHash) {
		t.Fatalf("%+v %v", got, err)
	}
	for _, c := range []struct{ protocol, visibility, password, want string }{
		{"", ccrow.VisibilityPassword, "", "ports.password"},
		{"", ccrow.VisibilityPassword, "short", "ports.password"},
		{"", ccrow.VisibilityPublic, "open sesame", "ports.password"},
		{"", ccrow.VisibilityPrivate, "open sesame", "ports.password"},
		{"", "", "open sesame", "ports.password"},
		{ccrow.PortTCP, ccrow.VisibilityPassword, "open sesame", "ports.visibility"},
	} {
		if got, err := ask(c.protocol, c.visibility, c.password); err == nil || !strings.Contains(err.Error(), c.want) || got.PasswordHash != "" {
			t.Errorf("%+v: %+v %v", c, got, err)
		}
	}
}
