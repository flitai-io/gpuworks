package cubesandbox

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestHermesGeneratedSupervisorsArePythonAndRequireNativeCapabilities(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	ready, err := hermesReadinessScript()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ready, "'/health'") || strings.Contains(ready, "/root/.openclaw") {
		t.Fatal("Hermes inherited an unauthenticated or legacy health probe")
	}
	for _, feature := range []string{"run_submission", "run_status", "run_events_sse", "session_resources"} {
		if !strings.Contains(ready, feature) {
			t.Fatal("required native capability omitted", feature)
		}
	}
	scripts := []string{fmt.Sprintf(hermesStart, "/tmp/test-config", strings.Repeat("a", 64)), ready, hermesIdle}
	for i, script := range scripts {
		command := exec.Command(python, "-c", "import ast,sys; ast.parse(sys.stdin.read())")
		command.Stdin = strings.NewReader(script)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("supervisor %d is invalid Python: %v %s", i, err, out)
		}
	}
}

func TestHermesKeepsRealContextAndBrokerOwnsOutputLimit(t *testing.T) {
	config := hermesConfiguration(Deployment{Model: "Qwen3-8B", Endpoint: "http://broker/v1", APIKey: "scoped", ContextWindow: 16384, MaxTokens: 2048})
	model := config["model"].(map[string]any)
	if model["context_length"] != 16384 {
		t.Fatal("real context was changed")
	}
	if _, exists := model["max_tokens"]; exists {
		t.Fatal("unsupported output config claims an ineffective cap")
	}
	if config["database"].(map[string]any)["journal_mode"] != "delete" {
		t.Fatal("remote-volume journal mode changed")
	}
	auxiliary := config["auxiliary"].(map[string]any)["compression"].(map[string]any)
	if auxiliary["context_length"] != 16384 {
		t.Fatal("compression uses an invented context window")
	}
}
