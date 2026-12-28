package api

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/commandlog"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/templateexport"
	benchreport "gpuworks.ai/gpuworks/pkg/bench/report"
)

// TestCrossSurfaceRedactionCanaryParity enforces that every server/report
// redaction surface (commandlog, template export for both admin and read-only
// callers, and benchmark report export across markdown/html/csv) hides the
// same canonical set of canary secrets while preserving non-secret structure.
// (aihelper's package-internal redactor is covered by the matching canary test
// in internal/server/aihelper/redaction_parity_contract_test.go.)
func TestCrossSurfaceRedactionCanaryParity(t *testing.T) {
	const (
		keyPrimary   = "sk-canary-primary-secret-1111"
		keySecondary = "canary-secondary-secret-2222"
		keyEquals    = "canary-equals-secret-3333"
		hfSecret     = "hf_CanaryTokenSecret444455556666"
		urlSecret    = "canary-url-pass-5555"
		bearerSecret = "canary-bearer-secret-6666"
	)
	allCanaries := []string{keyPrimary, keySecondary, keyEquals, hfSecret, urlSecret, bearerSecret}

	argv := []string{
		"vllm", "serve", "org/model",
		"--api-key", keyPrimary, keySecondary,
		"--hf-token=" + keyEquals,
		"--proxy-url", "https://alice:" + urlSecret + "@proxy.example.invalid:8443/v1",
	}
	// Separate command-only script (no `export HF_TOKEN=...` prefix) so
	// redactScript's env-assignment short-circuit cannot mask flag/URL/Bearer
	// redaction inside the script itself.
	flagAndURLScript := "curl -H 'Authorization: Bearer " + bearerSecret + "' https://alice:" + urlSecret + "@proxy.example.invalid/v1\n" +
		"vllm serve org/model --api-key " + keyPrimary + " " + keySecondary + " --hf-token=" + keyEquals
	envScript := "export HF_TOKEN=" + hfSecret + "\nvllm serve org/model"

	assertRedacted := func(surface, out string, secrets []string, mustContain ...string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(out, secret) {
				t.Errorf("%s leaked canary secret %q in output:\n%s", surface, secret, out)
			}
		}
		if !strings.Contains(out, "<redacted>") && !strings.Contains(out, "[REDACTED]") {
			t.Errorf("%s output lacks any redaction marker:\n%s", surface, out)
		}
		for _, keep := range mustContain {
			if !strings.Contains(out, keep) {
				t.Errorf("%s dropped expected non-secret marker %q in output:\n%s", surface, keep, out)
			}
		}
	}

	// 1. commandlog text, launch-argv, own-argv, and script surfaces.
	assertRedacted("commandlog.Redact", commandlog.Redact(flagAndURLScript), []string{keyPrimary, keySecondary, keyEquals, urlSecret, bearerSecret}, "org/model", "--api-key")
	assertRedacted("commandlog.RedactLaunchArgv", strings.Join(commandlog.RedactLaunchArgv(argv), " "), []string{keyPrimary, keySecondary, keyEquals, urlSecret}, "org/model", "--api-key")
	assertRedacted("commandlog.RedactOwnArgv", strings.Join(commandlog.RedactOwnArgv(argv), " "), []string{keyPrimary, keySecondary, keyEquals, urlSecret}, "org/model", "--api-key")
	assertRedacted("commandlog.RedactOwnScript/flags", commandlog.RedactOwnScript(flagAndURLScript), []string{keyPrimary, keySecondary, keyEquals, urlSecret, bearerSecret}, "org/model", "--api-key")
	assertRedacted("commandlog.RedactOwnScript/env", commandlog.RedactOwnScript(envScript), []string{hfSecret})

	// 2. templateexport for both admin (RedactSecrets: false) and read-only (RedactSecrets: true).
	for _, tc := range []struct {
		name          string
		redactSecrets bool
	}{
		{name: "templateexport/admin", redactSecrets: false},
		{name: "templateexport/readonly", redactSecrets: true},
	} {
		exp, err := templateexport.Build(templateexport.Input{
			DeploymentID:   1,
			DeploymentName: "canary-dep",
			Engine:         "vllm",
			Image:          "gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r1",
			Model: templateexport.ModelFacts{
				Source:            "huggingface",
				RepoID:            "org/model",
				Name:              "Canary Model",
				WeightBytes:       1 << 30,
				Operations:        []inferenceapi.Operation{{Type: "openai.chat"}},
				ResolvedRevisions: []string{"0123456789abcdef0123456789abcdef01234567"},
			},
			GPUs: []templateexport.GPUFact{{
				Name:       "NVIDIA A100-SXM4-80GB",
				Vendor:     "nvidia",
				MemoryMiB:  81920,
				ComputeCap: "8.0",
			}},
			GPUCount: 1,
			UserArgs: argv[3:],
			UserEnv: map[string]string{
				"HF_TOKEN":     hfSecret,
				"PROXY_URL":    "https://alice:" + urlSecret + "@proxy.example.invalid:8443/v1",
				"EXTRA_HEADER": "Authorization: Bearer " + bearerSecret,
			},
			IncludeEnv:    []string{"HF_TOKEN", "PROXY_URL", "EXTRA_HEADER"},
			RedactSecrets: tc.redactSecrets,
			Command: templateexport.Command{
				ManualCommand: flagAndURLScript,
			},
		})
		if err != nil {
			t.Fatalf("%s Build failed: %v", tc.name, err)
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(exp); err != nil {
			t.Fatalf("%s Encode failed: %v", tc.name, err)
		}
		assertRedacted(tc.name+"/json", buf.String(), allCanaries, "org/model", "--api-key", "PROXY_URL", "EXTRA_HEADER")
		assertRedacted(tc.name+"/yaml", exp.YAML, allCanaries, "org/model", "--api-key", "PROXY_URL", "EXTRA_HEADER")
	}

	// 3. pkg/bench/report across markdown, html, and csv renders.
	// Use a non-sensitive env key ("EXTRA_HEADER") to verify inline Bearer value
	// redaction rather than key-name redaction.
	snap, err := json.Marshal(map[string]any{
		"target_kind": "deployment",
		"engine":      "vllm",
		"model":       "org/model",
		"base_url":    "https://alice:" + urlSecret + "@proxy.example.invalid:8443/v1",
		"argv":        argv,
		"env": map[string]any{
			"HF_TOKEN":     hfSecret,
			"PROXY_URL":    "https://alice:" + urlSecret + "@proxy.example.invalid:8443/v1",
			"EXTRA_HEADER": "Authorization: Bearer " + bearerSecret,
		},
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	for _, format := range []string{"markdown", "html", "csv"} {
		doc, err := benchreport.Render(format, benchreport.Run{
			ID:             1,
			Name:           "canary-run",
			State:          "done",
			Mode:           "grid",
			Model:          "org/model",
			TargetSnapshot: snap,
			Points: []benchreport.Point{{
				State:       "done",
				Seq:         1,
				Concurrency: 1,
				Success:     1,
			}},
		})
		if err != nil {
			t.Fatalf("benchreport.Render(%s) failed: %v", format, err)
		}
		assertRedacted("benchreport/"+format, string(doc.Body), allCanaries, "org/model", "--api-key", "PROXY_URL", "EXTRA_HEADER")
	}
}
