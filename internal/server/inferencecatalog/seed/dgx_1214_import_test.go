package seed

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

// These optional profiles run one GB10 per node. The engine consumes the
// node count and rank directly, including the three-way native shard layout.
func TestImportableDGXSpark1214(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "build", "inference-templates", "deepseek-v41-1214-dgx", "dgx-spark.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := inferencecatalog.ParseYAML(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Models) != 1 || cat.Models[0].Source != "user" || cat.Models[0].ModelID != "deepseek-ai/deepseek-v4.1-flash-1214" {
		t.Fatal("expected one user catalog for DeepSeek-V4.1-Flash-1214")
	}
	profiles := map[string]struct {
		engine        string
		nodes, tp, pp int
		subfolder     string
	}{
		"exl3-hyperflare-gb10-x1-yaoning": {"hyperflare", 1, 1, 1, ""},
		// The generic scheduler requires TP to divide 64 attention heads.
		// TP1 x PP3 allocates the three ranks without requesting generic TP3.
		"fp4-spark-engine-gb10-tp3-yaoning": {"spark-engine", 3, 1, 3, ""},
		"fp8-sparking-gb10-tp4-yaoning":     {"sparking", 4, 4, 1, "rank${GPUWORKS_NODE_RANK}"},
	}
	if len(cat.Models[0].Specs) != len(profiles) {
		t.Fatal("unexpected DGX profile count")
	}
	for _, s := range cat.Models[0].Specs {
		t.Run(s.Name, func(t *testing.T) {
			want, ok := profiles[s.Name]
			if !ok || s.Engine != "callable" || s.Placement == nil {
				t.Fatal("unexpected callable profile")
			}
			if !strings.Contains(s.Image, "/dgx-1214-"+want.engine+"@sha256:") || !slices.Equal(s.Entrypoint, []string{"/usr/bin/python3", "-u", "/opt/yaoning/serve.py", want.engine}) {
				t.Fatal("image and launcher must identify the same engine")
			}
			if len(s.Dirs) != 1 || s.Dirs[0].MountPath != "/state" || !slices.Contains(s.Args, "/state") {
				t.Fatal("missing deployment storage")
			}
			if want.nodes == 1 && s.Dirs[0].LimitBytes < 487<<30 {
				t.Error("insufficient scratch space for the initial EXL3 export")
			}
			for _, src := range s.Weights.Sources {
				if src.Subfolder != want.subfolder || len(src.Revision) != 40 {
					t.Errorf("unexpected weight source %s at %q", src.RepoID, src.Subfolder)
				}
			}
			if want.nodes == 1 {
				if s.MultiNode != nil {
					t.Fatal("unexpected multi-node layout")
				}
			} else if layout := s.MultiNode.Effective(); layout == nil || layout.Nodes != want.nodes || layout.TP != want.tp || layout.PP != want.pp || layout.Replicas != 1 {
				t.Fatalf("incorrect layout %+v", layout)
			}
			args := strings.Join(s.Args, " ")
			if !strings.Contains(args, "--nodes ${GPUWORKS_NNODES} --rank ${GPUWORKS_NODE_RANK}") || strings.Contains(args, "--peers ${GPUWORKS_PEERS_FILE}") != (want.nodes > 1) {
				t.Errorf("unexpected rank arguments %s", args)
			}
			for _, c := range []struct {
				cards, nodes int
				accept       bool
			}{{1, want.nodes, true}, {2, want.nodes, false}, {1, want.nodes + 1, false}} {
				res, err := placement.Resolve(context.Background(), s.Placement.Resolver, placement.GPU{Count: c.cards, NNodes: c.nodes, Vendor: "nvidia", MinMemoryGiB: 119})
				if err != nil {
					t.Fatal(err)
				}
				if (res.Reason == "") != c.accept {
					t.Errorf("cards=%d nodes=%d reason=%q", c.cards, c.nodes, res.Reason)
				}
			}
		})
	}
}
