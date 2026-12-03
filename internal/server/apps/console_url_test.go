package apps

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// A resident service gets ${GPUWORKS_CONSOLE_URL} as a job does: the
// server address its node was installed to reach, in the desired state
// pushed for the instance and in the node's full desired state; empty for
// a node with none recorded.
func TestResidentServiceGetsTheConsoleURL(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	compose := strings.Replace(webOnly, "    image: example/web:1\n",
		"    image: example/web:1\n    environment:\n      CONSOLE: ${GPUWORKS_CONSOLE_URL:-}\n", 1)
	r.importCompose(t, compose)
	if err := r.st.SetNodeServerURL(r.a.UUID, "https://gpu.example.com"); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "web", NodeUUID: r.a.UUID})
	if err := r.svc.push(inst.ID); err != nil {
		t.Fatal(err)
	}
	pushes := r.nodes.pushed(r.a.UUID)
	if len(pushes) == 0 || len(pushes[len(pushes)-1].Apps) != 1 || pushes[len(pushes)-1].Apps[0].Env["CONSOLE"] != "https://gpu.example.com" {
		t.Fatalf("pushed = %+v", pushes)
	}
	states, err := r.svc.NodeAppStates(r.a.ID)
	if err != nil || len(states) != 1 || states[0].Env["CONSOLE"] != "https://gpu.example.com" {
		t.Fatalf("node desired state = %+v %v", states, err)
	}

	if err := r.st.SetNodeServerURL(r.a.UUID, ""); err != nil {
		t.Fatal(err)
	}
	states, err = r.svc.NodeAppStates(r.a.ID)
	if err != nil || len(states) != 1 || states[0].Env["CONSOLE"] != "" {
		t.Fatalf("no address recorded = %+v %v", states, err)
	}
}
