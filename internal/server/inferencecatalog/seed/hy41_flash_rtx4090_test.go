package seed

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/chipmatch"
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
			checkHy41RTX4090Profile(t, s)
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

func TestHy41Fast4Import(t *testing.T) {
	p := filepath.Join("..", "..", "..", "..", "build", "inference-templates", "hy41-flash-rtx4090", "fast4.yaml")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	const token = "__FAST4_SHA256__"
	if strings.Count(string(data), token) != 1 {
		t.Fatal("the build must replace exactly one runtime digest")
	}
	manifest := []byte(fmt.Sprintf("%x  llama-server\n%x  libggml.so\n", sha256.Sum256([]byte("binary")), sha256.Sum256([]byte("library"))))
	built := strings.ReplaceAll(string(data), token, fmt.Sprintf("%x", sha256.Sum256(manifest)))
	flat, err := inferencecatalog.ParseYAML([]byte(built))
	if err != nil {
		t.Fatalf("operator-built fast4 file must pass the catalog importer: %v", err)
	}
	if len(flat.Models) != 1 || len(flat.Models[0].Specs) != 1 {
		t.Fatal("expected a single optional fast4 profile")
	}
	checkHy41RTX4090Profile(t, flat.Models[0].Specs[0])
	checkHy41Fast4Staging(t, flat.Models[0].Specs[0], manifest)
}

func checkHy41Fast4Staging(t *testing.T, s inferencecatalog.InferenceSpec, manifest []byte) {
	t.Helper()
	work := t.TempDir()
	source := filepath.Join(work, "hy41-fast4")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, contents []byte, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(source, name)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, contents, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("SHA256SUMS", manifest, 0444)
	write("llama-server", []byte("binary"), 0555)
	write("libggml.so", []byte("library"), 0444)
	run := func(ok bool) {
		t.Helper()
		script := strings.ReplaceAll(s.PreStartScript, "/tmp/hy41-fast4", "staged")
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "GPUWORKS_MODEL_PATH="+work)
		if out, err := cmd.CombinedOutput(); (err == nil) != ok {
			t.Fatalf("fast4 setup (want success=%t): %v, %s", ok, err, out)
		}
	}
	run(true)
	run(true)
	write("libggml.so", []byte("tampered"), 0444)
	run(false)
	write("libggml.so", []byte("library"), 0444)
	write("SHA256SUMS", []byte(fmt.Sprintf("%x  llama-server\n", sha256.Sum256([]byte("binary")))), 0444)
	run(false)
}

func checkHy41RTX4090Profile(t *testing.T, s inferencecatalog.InferenceSpec) {
	t.Helper()
	const repo = "ghcr.io/ggml-org/llama.cpp@sha256:"
	if !strings.HasPrefix(s.Image, repo) {
		t.Fatalf("the CUDA build requires a pinned llama.cpp image, got %q", s.Image)
	}
	mirror := strings.Replace(s.Image, "ghcr.io/", "ghcr.nju.edu.cn/", 1)
	if !slices.Equal(s.ImageSources, []string{mirror}) {
		t.Fatalf("mirror and upstream must pin the same CUDA build: %v", s.ImageSources)
	}
	pred := chipmatch.Predicate{Vendor: s.GPUs.Vendor, Name: s.GPUs.Name, CC: s.GPUs.CC}
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"NVIDIA GeForce RTX 4090", true}, {"RTX-4090", true}, {"RTX4090", true},
		{"GeForce RTX 4090 48GB", true}, {"RTX 4090 (24 GB)", true},
		{"RTX 4090D", false}, {"NVIDIA GeForce RTX 4090 D", false}, {"GeForce RTX 4090 D", false},
		{"NVIDIA GeForce RTX 4090 Laptop GPU", false}, {"GeForce RTX 4090 Laptop GPU", false},
		{"NOTRTX 4090", false}, {"RTX 40900", false},
	} {
		if got := chipmatch.Evaluate(chipmatch.GPU{Vendor: "nvidia", Name: tc.name, CC: 8.9}, pred); got.Matched != tc.want {
			t.Errorf("RTX 4090 selector on %q matched %t, want %t", tc.name, got.Matched, tc.want)
		}
	}
}
