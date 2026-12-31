package computecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestShellLine(t *testing.T) {
	for want, argv := range map[string][]string{
		"":                               nil,
		"/entry.sh serve --port=80":      {"/entry.sh", "serve", "--port=80"},
		"jupyter lab && true":            {"/bin/sh", "-c", "jupyter lab && true"},
		`bash -c 'echo it'\''s "$HOME"'`: {"bash", "-c", `echo it's "$HOME"`},
		"run ''":                         {"run", ""},
	} {
		if got := shellLine(argv); got != want {
			t.Errorf("%q: %s, want %s", argv, got, want)
		}
	}
}

// programFleet is nodes a to d, of which c has the image and d is away.
type programFleet struct {
	Store
	Nodes
	asked  []string
	failed map[string]error
}

func (f *programFleet) ComputeContainerPolicy() ccrow.Policy { return open() }
func (f *programFleet) ComputeContainerNodes(context.Context) ([]ccrow.Node, error) {
	return []ccrow.Node{node(0, 1, 0).Node, node(1, 1, 0).Node, node(2, 1, 0).Node, node(3, 1, 0).Node}, nil
}
func (f *programFleet) NodesWithImage(string) (map[uint]bool, error) {
	return map[uint]bool{2: true, 3: true}, nil
}
func (f *programFleet) HasCap(node, _ string) bool { return node != "d" }
func (f *programFleet) ImagePullPlan(uint, string, []string) ([]proto.ImagePullCandidate, error) {
	return []proto.ImagePullCandidate{{Ref: "mirror/x:1"}}, nil
}
func (f *programFleet) CallNode(_ context.Context, node, method string, params any) (json.RawMessage, error) {
	p := params.(proto.ComputeContainerImageProgramParams)
	if method != proto.RPCComputeContainerImageProgram || p.Image != "x:1" || len(p.ImagePullCandidates) != 1 {
		return nil, errors.New("unexpected call")
	}
	f.asked = append(f.asked, node)
	return json.RawMessage(`{"entrypoint":["/entry"],"cmd":["serve all"]}`), f.failed[node]
}

func TestTheNodeWithTheImageSaysWhatItRuns(t *testing.T) {
	away := errors.New("no way to the registry")
	for name, tc := range map[string]struct {
		failed map[string]error
		asked  []string
		from   string
	}{
		"at once":            {nil, []string{"c"}, "c"},
		"from the next node": {map[string]error{"c": away}, []string{"c", "a"}, "a"},
		"not at all":         {map[string]error{"c": away, "a": away}, []string{"c", "a"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &programFleet{failed: tc.failed}
			got, from, err := New(Config{Store: f, Nodes: f}).ImageProgram(t.Context(), Caller{UserID: 1}, "x:1")
			if from != tc.from || !slices.Equal(f.asked, tc.asked) {
				t.Fatalf("asked %v, answered by %q (%v)", f.asked, from, err)
			}
			if tc.from == "" {
				var refused *messages.ProductError
				if !errors.As(err, &refused) || refused.Code() != messages.ErrorComputeContainerImageUnread {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil || got.Command != "/entry 'serve all'" {
				t.Fatalf("command = %q, %v", got.Command, err)
			}
		})
	}
}
