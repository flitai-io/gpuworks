package seed

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestHy41GGUF4090Profiles(t *testing.T) {
	const model = "xylolabs/hy4.1-flash-gguf"
	for _, profile := range []struct {
		suffix         string
		cards          int
		gib            float64
		slots, context string
	}{
		{"24g-8gpu-1m", 8, 23.9, "1", "1048576"},
		{"48g-2gpu-throughput", 2, 47.9, "32", "262144"},
		{"48g-4gpu-1m", 4, 47.9, "1", "1048576"},
	} {
		t.Run(profile.suffix, func(t *testing.T) {
			_, s := catalogSpec(t, model, "q3km-llamacpp-rtx4090-"+profile.suffix)
			for _, tc := range []struct {
				cards, nodes int
				memory       float64
				want         bool
			}{
				{profile.cards, 1, profile.gib, true},
				{profile.cards / 2, 1, profile.gib, false},
				{profile.cards, 2, profile.gib, false},
				{profile.cards, 1, profile.gib / 2, false},
			} {
				res, err := placement.Resolve(t.Context(), s.Placement.Resolver, placement.GPU{
					Vendor: "nvidia", Count: tc.cards, NNodes: tc.nodes, MinMemoryGiB: tc.memory,
				})
				if err != nil || (res.Reason == "") != tc.want {
					t.Errorf("placement %+v: reason %q, error %v", tc, res.Reason, err)
				}
			}
			for flag, value := range map[string]string{
				"--ctx-size": profile.context, "--parallel": profile.slots,
				"--split-mode": "layer", "--override-tensor": "^per_layer_token_embd\\.weight$=CPU",
			} {
				pos := slices.Index(s.Args, flag)
				if pos < 0 || pos+1 == len(s.Args) || s.Args[pos+1] != value {
					t.Errorf("want %s %q in %v", flag, value, s.Args)
				}
			}
			if len(s.Components) != 2 || len(s.Weights.Sources) != 1 {
				t.Fatal("need exactly two individual GGUF files")
			}
			// The upstream repository contains over 1 TB of unrelated quantizations.
			first := s.Weights.Sources[0]
			for i, name := range []string{"Hy4.1-flash-Q3_K_M-00001-of-00002.gguf", "Hy4.1-flash-Q3_K_M-00002-of-00002.gguf"} {
				c := s.Components[i]
				want := first
				want.Subfolder = name
				if !slices.Equal(c.Weights.Sources, []inferencecatalog.WeightSource{want}) || (i == 0 && first != want) {
					t.Fatalf("wrong shard source for %s: %+v", c.Name, c.Weights.Sources)
				}
			}
			checkHy41ShardLinks(t, s)
		})
	}
}

// Exercise the actual script with separate read-only inputs, including a restart.
func checkHy41ShardLinks(t *testing.T, s inferencecatalog.InferenceSpec) {
	t.Helper()
	work := t.TempDir()
	script := strings.NewReplacer(
		"${GPUWORKS_MODEL_PATH}", "$PWD/primary",
		s.Components[1].MountPath+"/", "$PWD/auxiliary/",
		"/tmp/hy41-q3km", "links",
	).Replace(s.PreStartScript)
	run := func() error {
		cmd := exec.Command("sh", "-eu", "-c", script)
		cmd.Dir = work
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("pre-start: %s", output)
		}
		return err
	}
	for i, dir := range []string{"primary", "auxiliary"} {
		if err := os.Mkdir(filepath.Join(work, dir), 0700); err != nil {
			t.Fatal(err)
		}
		file := s.Components[i].Weights.Sources[0].Subfolder
		if err := os.WriteFile(filepath.Join(work, dir, file), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
		if i == 0 && run() == nil {
			t.Fatal("pre-start accepted a missing shard")
		}
	}
	for range 2 {
		if err := run(); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"primary", "auxiliary"} {
		file := s.Components[i].Weights.Sources[0].Subfolder
		got, err := os.ReadFile(filepath.Join(work, "links", file))
		if err != nil || string(got) != want {
			t.Fatalf("read %s: %q, %v", file, got, err)
		}
	}
}
