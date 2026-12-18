package seed

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/pkg/catalogasset"
)

const (
	ovis25OverlayAsset = "assets/ovis2.5-tokenizer-overlay.tar.gz"
	ovis25OverlayDir   = "/opt/gpuworks/ovis2.5-tokenizer"
	ovis25OverlayFile  = "ovis2.5_tokenizer_overlay.py"
	ovis25OverlaySHA   = "4ca6df0f88a936e0e9217be4e11fe0395b12f57ce5420b9d20340d6a5a2e70e0"
	ovis25OverlayBytes = 1873
	ovis25WritableView = "/tmp/gpuworks-ovis2.5-model"
)

var ovis25RequiredTokens = []string{
	"<image>",
	"<video>",
	"<ovis_visual_atom>",
	"<ovis_image_start>",
	"<ovis_image_end>",
	"<ovis_video_start>",
	"<ovis_video_end>",
	"<|image_pad|>",
}

func readOvis25OverlayArchive(t *testing.T, modelDir string) map[string][]byte {
	t.Helper()
	raw, err := fs.ReadFile(embeddedCatalog, modelDir+"/"+ovis25OverlayAsset)
	if err != nil {
		t.Fatalf("embedded overlay asset %s: %v", ovis25OverlayAsset, err)
	}
	if _, err := catalogasset.ValidateTarGzip(bytes.NewReader(raw)); err != nil {
		t.Fatalf("overlay asset is not accepted by the agent: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	entries := map[string][]byte{}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		entries[header.Name] = body
	}
	return entries
}

func writeOvis25OverlayScript(t *testing.T, modelDir string) string {
	t.Helper()
	entries := readOvis25OverlayArchive(t, modelDir)
	body, ok := entries[ovis25OverlayFile]
	if !ok || len(entries) != 1 {
		t.Fatalf("archive %s holds %d files, want only %s", ovis25OverlayAsset, len(entries), ovis25OverlayFile)
	}
	script := filepath.Join(t.TempDir(), ovis25OverlayFile)
	if err := os.WriteFile(script, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return script
}

func ovis25RuntimeAssets(assets []inferencecatalog.Asset) []proto.RuntimeAsset {
	var out []proto.RuntimeAsset
	for _, asset := range assets {
		out = append(out, proto.RuntimeAsset{
			File: asset.File, SHA256: asset.SHA256, SizeBytes: asset.SizeBytes, UnpackTo: asset.UnpackTo,
		})
	}
	return out
}

func TestOvis25PPUSpecsShipTokenizerOverlay(t *testing.T) {
	for _, tc := range []struct {
		modelID  string
		modelDir string
		specName string
		sentinel string
		wantArgs []string
	}{
		{
			modelID:  "ath-maas/ovis2.5-9b",
			modelDir: "catalog/models/ath-maas/ovis2.5-9b",
			specName: "bf16-vllm-ppu-d73b2283",
			sentinel: "ovis2.5-9b",
			wantArgs: []string{
				"--limit-mm-per-prompt", `{"image":1,"video":0}`,
				"--trust-remote-code",
			},
		},
		{
			modelID:  "ath-maas/ovis2.5-9b-ppu",
			modelDir: "catalog/models/ath-maas/ovis2.5-9b-ppu",
			specName: "bf16-vllm-ppu-d73b2283-alias",
			sentinel: "ovis2.5-9b-ppu",
			wantArgs: []string{
				"--tensor-parallel-size", "1",
				"--max-model-len", "40960",
				"--max-num-seqs", "1",
				"--limit-mm-per-prompt", `{"image":1,"video":0}`,
				"--gpu-memory-utilization", "0.88",
				"--trust-remote-code",
			},
		},
	} {
		t.Run(tc.specName, func(t *testing.T) {
			_, spec := catalogSpec(t, tc.modelID, tc.specName)
			if spec.Image != "gpuworks/gpuworks-runner:hggc13.0-vllm0.23.0-r2" {
				t.Fatalf("image=%q", spec.Image)
			}
			if len(spec.Assets) != 1 {
				t.Fatalf("assets=%+v, want exactly the tokenizer overlay", spec.Assets)
			}
			if !slices.Equal(spec.Args, tc.wantArgs) {
				t.Fatalf("args=%v, want %v", spec.Args, tc.wantArgs)
			}
			asset := spec.Assets[0]
			if asset.File != ovis25OverlayAsset || asset.SHA256 != ovis25OverlaySHA || asset.SizeBytes != ovis25OverlayBytes || asset.UnpackTo != ovis25OverlayDir {
				t.Fatalf("asset=%+v", asset)
			}
			raw, err := fs.ReadFile(embeddedCatalog, tc.modelDir+"/"+ovis25OverlayAsset)
			if err != nil {
				t.Fatal(err)
			}
			if digest := fmt.Sprintf("%x", sha256.Sum256(raw)); digest != ovis25OverlaySHA {
				t.Fatalf("asset digest=%s, want %s", digest, ovis25OverlaySHA)
			}
			scriptRef := ovis25OverlayDir + "/" + ovis25OverlayFile
			wantPreStart := []string{"python3", scriptRef, "${GPUWORKS_MODEL_PATH}", ovis25WritableView}
			if spec.PreStartScript != "" || !slices.Equal(spec.PreStartArgv, wantPreStart) {
				t.Fatalf("pre-start=%q %q, want argv %q", spec.PreStartScript, spec.PreStartArgv, wantPreStart)
			}
			if len(spec.Entrypoint) != 4 || spec.Entrypoint[0] != "/bin/sh" || spec.Entrypoint[1] != "-c" ||
				spec.Entrypoint[2] != "shift\nexec vllm serve /tmp/gpuworks-ovis2.5-model \"$@\"\n" ||
				spec.Entrypoint[3] != tc.sentinel {
				t.Fatalf("entrypoint=%#v", spec.Entrypoint)
			}

			engine, err := deploy.SelectEngine(spec.Engine)
			if err != nil {
				t.Fatalf("engine %q is not selectable: %v", spec.Engine, err)
			}
			launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
				Engine:         engine,
				Image:          spec.Image,
				Entrypoint:     spec.Entrypoint,
				PreStartArgv:   spec.PreStartArgv,
				PreStartScript: spec.PreStartScript,
				RuntimeAssets:  ovis25RuntimeAssets(spec.Assets),
				Params: deploy.Params{
					ModelPath: deploy.DefaultModelMount, APIPort: 30000, NNodes: 1,
					AssignedGPUs: 1, TensorParallel: 1, Vendor: spec.GPUs.Vendor,
					TemplateArgs: spec.Args,
				},
			})
			if err != nil {
				t.Fatalf("ResolveLaunch: %v", err)
			}
			command := strings.Join(append(append([]string(nil), launch.Entrypoint...), launch.Argv...), " ")
			for _, want := range []string{
				"/bin/sh -c", "exec vllm serve /tmp/gpuworks-ovis2.5-model", "--port 30000",
				"--limit-mm-per-prompt", `"image":1`, `"video":0`, "--trust-remote-code",
			} {
				if !strings.Contains(command, want) {
					t.Errorf("resolved launch lacks %q: %s", want, command)
				}
			}
			if len(launch.Argv) == 0 || launch.Argv[0] != "/model" {
				t.Fatalf("resolved launch argv=%v, want the adapter model sentinel first", launch.Argv)
			}
			if !strings.HasPrefix(launch.Entrypoint[2], "shift\nexec vllm serve "+ovis25WritableView) {
				t.Fatalf("wrapper does not drop the model sentinel before serving the writable view: %q", launch.Entrypoint[2])
			}
			wantResolvedPreStart := []string{"python3", scriptRef, deploy.DefaultModelMount, ovis25WritableView}
			if launch.PreStartScript != "" || !slices.Equal(launch.PreStartArgv, wantResolvedPreStart) {
				t.Errorf("resolved pre-start=%q %q, want argv %q", launch.PreStartScript, launch.PreStartArgv, wantResolvedPreStart)
			}
		})
	}
}

// TestOvis25PreStartArgvPreservesModelMountWithSpaces runs the preparation and
// engine wrapper as the agent does: each resolved pre_start_argv element is
// single-quoted into the shell wrapper before exec'ing the engine command.
// The model mount is where the deployment actually puts the checkpoint, so a
// path containing spaces must reach the helper as one argv element.
func TestOvis25PreStartArgvPreservesModelMountWithSpaces(t *testing.T) {
	ovis25Python(t)
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	script := writeOvis25OverlayScript(t, "catalog/models/ath-maas/ovis2.5-9b")
	for _, tc := range []struct {
		modelID  string
		specName string
	}{
		{"ath-maas/ovis2.5-9b", "bf16-vllm-ppu-d73b2283"},
		{"ath-maas/ovis2.5-9b-ppu", "bf16-vllm-ppu-d73b2283-alias"},
	} {
		for _, mount := range []struct {
			name     string
			override string
			actual   string
		}{
			{name: "default mount", actual: deploy.DefaultModelMount},
			{name: "mount with spaces", override: "/weights/Ovis 9B", actual: "/weights/Ovis 9B"},
		} {
			t.Run(tc.specName+"/"+mount.name, func(t *testing.T) {
				_, spec := catalogSpec(t, tc.modelID, tc.specName)
				model := copyOvis25Fixture(t, "testdata/ovis2.5-tokenizer")
				if mount.override != "" {
					spaced := filepath.Join(t.TempDir(), "weights", "Ovis 9B")
					if err := os.MkdirAll(filepath.Dir(spaced), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(model, spaced); err != nil {
						t.Fatal(err)
					}
					model = spaced
				}
				before, err := os.ReadFile(filepath.Join(model, "tokenizer_config.json"))
				if err != nil {
					t.Fatal(err)
				}

				bin := t.TempDir()
				record := filepath.Join(bin, "engine-argv")
				stub := "#!/bin/sh\nprintf '%s\\000' \"$@\" > \"$GPUWORKS_TEST_ARGV_RECORD\"\n"
				if err := os.WriteFile(filepath.Join(bin, "vllm"), []byte(stub), 0o755); err != nil {
					t.Fatal(err)
				}

				engine, err := deploy.SelectEngine(spec.Engine)
				if err != nil {
					t.Fatal(err)
				}
				var override deploy.ContainerOverrides
				if mount.override != "" {
					raw, err := json.Marshal(map[string]string{"model_mount_path": mount.override})
					if err != nil {
						t.Fatal(err)
					}
					override, err = deploy.DecodeContainerOverrides(raw)
					if err != nil {
						t.Fatalf("DecodeContainerOverrides: %v", err)
					}
				}
				launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
					Engine:             engine,
					Image:              spec.Image,
					Entrypoint:         spec.Entrypoint,
					PreStartArgv:       spec.PreStartArgv,
					PreStartScript:     spec.PreStartScript,
					RuntimeAssets:      ovis25RuntimeAssets(spec.Assets),
					ContainerOverrides: override,
					Params: deploy.Params{
						ModelPath: deploy.DefaultModelMount, APIPort: 30000, NNodes: 1,
						AssignedGPUs: 1, TensorParallel: 1, Vendor: spec.GPUs.Vendor,
						TemplateArgs: spec.Args,
					},
				})
				if err != nil {
					t.Fatalf("ResolveLaunch: %v", err)
				}
				if launch.PreStartScript != "" || len(launch.PreStartArgv) != 4 || launch.PreStartArgv[2] != mount.actual {
					t.Fatalf("resolved pre-start=%q %q, want model mount %q", launch.PreStartScript, launch.PreStartArgv, mount.actual)
				}
				if got := launch.ModelMount; got != mount.actual {
					t.Fatalf("model mount=%q, want %q", got, mount.actual)
				}

				// The deployment mounts the temporary checkpoint at the
				// container path. Substitute only that mount point when
				// executing the wrapper on the test host.
				preStartArgv := append([]string(nil), launch.PreStartArgv...)
				preStartArgv[1] = script
				preStartArgv[2] = model
				preStartArgv[3] = filepath.Join(t.TempDir(), "writable-view")
				entrypoint := append([]string(nil), launch.Entrypoint...)
				entrypoint[2] = strings.ReplaceAll(entrypoint[2], ovis25WritableView, preStartArgv[3])

				// Match agent/engine applyPreStart: one shell-quoted argv,
				// then exec "$@" with the engine entrypoint followed by argv.
				wrapper := filepath.Join(t.TempDir(), "pre-start.sh")
				var scriptText strings.Builder
				scriptText.WriteString("#!/bin/sh\nset -eu\n")
				for index, arg := range preStartArgv {
					if index > 0 {
						scriptText.WriteByte(' ')
					}
					scriptText.WriteString("'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'")
				}
				scriptText.WriteString("\nexec \"$@\"\n")
				if err := os.WriteFile(wrapper, []byte(scriptText.String()), 0o755); err != nil {
					t.Fatal(err)
				}
				command := append(entrypoint, launch.Argv...)
				cmd := exec.Command("/bin/sh", append([]string{wrapper}, command...)...)
				cmd.Env = append(os.Environ(),
					"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
					"GPUWORKS_TEST_ARGV_RECORD="+record,
				)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("pre-start wrapper failed: %v\n%s", err, out)
				}
				if !strings.Contains(string(out), "prepared "+preStartArgv[3]) {
					t.Errorf("preparation output = %q, want prepared destination %q", out, preStartArgv[3])
				}
				if _, err := os.Stat(preStartArgv[3]); err != nil {
					t.Fatalf("prepared view %q was not created: %v", preStartArgv[3], err)
				}
				if target, err := os.Readlink(filepath.Join(preStartArgv[3], "config.json")); err != nil || target != filepath.Join(model, "config.json") {
					t.Fatalf("prepared view source symlink=%q err=%v, want %q", target, err, filepath.Join(model, "config.json"))
				}

				repaired := decodeOvis25Config(t, filepath.Join(preStartArgv[3], "tokenizer_config.json"))
				for _, token := range ovis25RequiredTokens {
					if !slices.Contains(ovis25StringSlice(repaired["additional_special_tokens"]), token) {
						t.Errorf("prepared view missing token %q", token)
					}
				}
				after, err := os.ReadFile(filepath.Join(model, "tokenizer_config.json"))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(before, after) {
					t.Fatal("preparation modified the source tokenizer_config.json")
				}
				engineArgv, err := os.ReadFile(record)
				if err != nil {
					t.Fatal(err)
				}
				got := strings.Split(strings.TrimSuffix(string(engineArgv), "\x00"), "\x00")
				want := append([]string{"serve", preStartArgv[3]}, launch.Argv[1:]...)
				if !slices.Equal(got, want) {
					t.Errorf("engine argv=%q, want %q", got, want)
				}
			})
		}
	}
}

func ovis25Python(t *testing.T) string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatal(err)
		}
		t.Skip("python3 is required to execute the Ovis2.5 tokenizer overlay")
	}
	return python
}

func runOvis25Overlay(t *testing.T, python, script, source, destination string) (string, error) {
	t.Helper()
	cmd := exec.Command(python, script, source, destination)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func copyOvis25Fixture(t *testing.T, source string) string {
	t.Helper()
	root := t.TempDir()
	body, err := os.ReadFile(filepath.Join(source, "tokenizer_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tokenizer_config.json"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(`{"model_type":"ovis2_5"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func decodeOvis25Config(t *testing.T, path string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	return config
}

func TestOvis25TokenizerOverlayRepairsProcessorTokens(t *testing.T) {
	python := ovis25Python(t)
	script := writeOvis25OverlayScript(t, "catalog/models/ath-maas/ovis2.5-9b")
	fixture := "testdata/ovis2.5-tokenizer"

	for _, tc := range []struct {
		name string
		set  func(map[string]any)
	}{
		{name: "observed empty extra mapping", set: func(map[string]any) {}},
		{name: "missing additional tokens", set: func(config map[string]any) {
			delete(config, "additional_special_tokens")
			delete(config, "extra_special_tokens")
		}},
		{name: "missing additional tokens with empty extra mapping", set: func(config map[string]any) {
			delete(config, "additional_special_tokens")
			config["extra_special_tokens"] = map[string]any{}
		}},
		{name: "missing extra with additional present", set: func(config map[string]any) {
			delete(config, "extra_special_tokens")
		}},
		{name: "extra token list", set: func(config map[string]any) {
			config["extra_special_tokens"] = []any{"<custom_extra>"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := copyOvis25Fixture(t, fixture)
			configPath := filepath.Join(source, "tokenizer_config.json")
			config := decodeOvis25Config(t, configPath)
			tc.set(config)
			body, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(configPath, body, 0o644); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			destination := filepath.Join(t.TempDir(), "view")
			if out, err := runOvis25Overlay(t, python, script, source, destination); err != nil {
				t.Fatalf("overlay failed: %v\n%s", err, out)
			}
			repaired := decodeOvis25Config(t, filepath.Join(destination, "tokenizer_config.json"))
			additional := ovis25StringSlice(repaired["additional_special_tokens"])
			for _, token := range ovis25RequiredTokens {
				if !slices.Contains(additional, token) {
					t.Errorf("additional_special_tokens missing %q: %v", token, additional)
				}
			}
			// Transformers 5 converts additional_special_tokens when
			// extra_special_tokens is absent or falsy. An empty observed mapping
			// must be removed; a populated mapping is consumed as named
			// model-specific tokens, while an explicit list remains active.
			extra, hasExtra := repaired["extra_special_tokens"]
			switch tc.name {
			case "observed empty extra mapping", "missing additional tokens with empty extra mapping":
				if hasExtra {
					t.Errorf("empty extra_special_tokens was not cleared: %#v", extra)
				}
			case "extra token list":
				active := ovis25StringSlice(extra)
				if !slices.Contains(active, "<custom_extra>") {
					t.Errorf("existing extra token was lost: %v", active)
				}
				for _, token := range ovis25RequiredTokens {
					if !slices.Contains(active, token) {
						t.Errorf("active extra_special_tokens missing %q: %v", token, active)
					}
				}
			}
			if !slices.Contains(ovis25StringSlice(repaired["additional_special_tokens"]), "<ovis_visual_atom>") {
				t.Fatal("required visual atom token was not preserved")
			}
			if !strings.HasPrefix(tc.name, "missing additional tokens") &&
				!slices.Contains(ovis25StringSlice(repaired["additional_special_tokens"]), "<|im_start|>") {
				t.Fatal("existing unrelated special token was lost")
			}
			if got := ovis25ConfigString(repaired, "tokenizer_class"); got != "Qwen2Tokenizer" {
				t.Fatalf("tokenizer_class=%q", got)
			}
			after, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("overlay modified the read-only source config")
			}
			if target, err := os.Readlink(filepath.Join(destination, "config.json")); err != nil || target != filepath.Join(source, "config.json") {
				t.Fatalf("config.json symlink=%q err=%v", target, err)
			}
			if info, err := os.Lstat(filepath.Join(destination, "tokenizer_config.json")); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("destination tokenizer_config is not a regular file: info=%v err=%v", info, err)
			}

			first, err := os.ReadFile(filepath.Join(destination, "tokenizer_config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if out, err := runOvis25Overlay(t, python, script, source, destination); err != nil {
				t.Fatalf("second overlay run failed: %v\n%s", err, out)
			}
			second, err := os.ReadFile(filepath.Join(destination, "tokenizer_config.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first, second) {
				t.Fatal("overlay is not idempotent across restarts")
			}
		})
	}
}

func TestOvis25TokenizerOverlayRejectsBadInputs(t *testing.T) {
	python := ovis25Python(t)
	script := writeOvis25OverlayScript(t, "catalog/models/ath-maas/ovis2.5-9b")
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) string
		want  string
	}{
		{
			name: "missing config",
			setup: func(t *testing.T) string {
				return t.TempDir()
			},
			want: "missing tokenizer_config.json",
		},
		{
			name: "invalid json",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				if err := os.WriteFile(filepath.Join(root, "tokenizer_config.json"), []byte("{not-json"), 0o644); err != nil {
					t.Fatal(err)
				}
				return root
			},
			want: "invalid tokenizer_config.json",
		},
		{
			name: "non object",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				if err := os.WriteFile(filepath.Join(root, "tokenizer_config.json"), []byte(`[]`), 0o644); err != nil {
					t.Fatal(err)
				}
				return root
			},
			want: "must contain a JSON object",
		},
		{
			name: "non list additional tokens",
			setup: func(t *testing.T) string {
				root := copyOvis25Fixture(t, "testdata/ovis2.5-tokenizer")
				config := decodeOvis25Config(t, filepath.Join(root, "tokenizer_config.json"))
				config["additional_special_tokens"] = "<image>"
				body, err := json.Marshal(config)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "tokenizer_config.json"), body, 0o644); err != nil {
					t.Fatal(err)
				}
				return root
			},
			want: "additional_special_tokens must be a list",
		},
		{
			name: "non-empty extra mapping",
			setup: func(t *testing.T) string {
				root := copyOvis25Fixture(t, "testdata/ovis2.5-tokenizer")
				config := decodeOvis25Config(t, filepath.Join(root, "tokenizer_config.json"))
				config["extra_special_tokens"] = map[string]any{"image_token": "<image>"}
				body, err := json.Marshal(config)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "tokenizer_config.json"), body, 0o644); err != nil {
					t.Fatal(err)
				}
				return root
			},
			want: "non-empty extra_special_tokens mapping is unsupported",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := tc.setup(t)
			out, err := runOvis25Overlay(t, python, script, source, filepath.Join(t.TempDir(), "view"))
			if err == nil {
				t.Fatalf("overlay accepted invalid input:\n%s", out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("error output=%q, want %q", out, tc.want)
			}
		})
	}
}

func ovis25StringSlice(value any) []string {
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func ovis25ConfigString(config map[string]any, key string) string {
	value, _ := config[key].(string)
	return value
}
