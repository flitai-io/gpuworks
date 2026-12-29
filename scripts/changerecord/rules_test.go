package main

import (
	"os"
	"testing"
)

func TestClassifyBusFixDoesNotTrigger(t *testing.T) {
	rules, err := parseRules(mustRules(t))
	if err != nil {
		t.Fatal(err)
	}
	contract, decision := classify(rules, []string{
		"internal/server/bus/bus.go",
		"internal/server/bus/bus_test.go",
	})
	if len(contract) != 0 || len(decision) != 0 {
		t.Fatalf("bus fix triggered contract=%v decision=%v", contract, decision)
	}
}

func TestContractRequiresDocs(t *testing.T) {
	rules, err := parseRules(mustRules(t))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"internal/server/api/errors.go", "internal/server/api/errors_test.go"}
	contract, _ := classify(rules, files)
	if len(contract) != 1 || contract[0] != "internal/server/api/errors.go" {
		t.Fatalf("contract = %v", contract)
	}
	if contractSatisfied(files) {
		t.Fatal("test file must not satisfy the docs requirement")
	}
	if !contractSatisfied(append(files, "docs/reference/api.md")) {
		t.Fatal("docs/ change should satisfy")
	}
	if contractSatisfied([]string{"docs-en/reference/api.md"}) {
		t.Fatal("translation alone must not satisfy")
	}
}

func TestDecisionRecord(t *testing.T) {
	if decisionRecorded([]string{"---\ntitle: x\n---\n"}) {
		t.Fatal("missing fields")
	}
	body := "---\ndecision: keep the random port\nrejected: a fixed port range\n---\n\nwhy\n"
	if !decisionRecorded([]string{body}) {
		t.Fatal("both fields present")
	}
}

func TestRealRulesLeaveBusAlone(t *testing.T) {
	raw, err := os.ReadFile("../change-record-rules.txt")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := parseRules(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	contract, decision := classify(rules, []string{
		"internal/server/bus/bus.go",
		"internal/server/bus/bus_test.go",
	})
	if len(contract) != 0 || len(decision) != 0 {
		t.Fatalf("bus fix triggered contract=%v decision=%v", contract, decision)
	}
}

func TestMatchGlobDoublestarEdgeCases(t *testing.T) {
	cases := []struct {
		glob string
		name string
		want bool
	}{
		// Mid-path /**/ with zero, one, and two segments
		{"internal/server/inferencecatalog/seed/catalog/models/**/model.yaml", "internal/server/inferencecatalog/seed/catalog/models/model.yaml", true},
		{"internal/server/inferencecatalog/seed/catalog/models/**/model.yaml", "internal/server/inferencecatalog/seed/catalog/models/qwen/model.yaml", true},
		{"internal/server/inferencecatalog/seed/catalog/models/**/model.yaml", "internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1214/model.yaml", true},
		{"internal/server/inferencecatalog/seed/catalog/models/**/model.yaml", "internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1214/README.en.md", false},
		{"internal/server/inferencecatalog/seed/catalog/models/**/model.yaml", "internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1214/other.yaml", false},
		{"internal/server/inferencecatalog/seed/catalog/models/**/model.yaml", "internal/server/inferencecatalog/seed/catalog/models_extra/qwen/model.yaml", false},
		// Mid-path /**/ combined with trailing /**
		{"a/**/b/**", "a/b", true},
		{"a/**/b/**", "a/b/y", true},
		{"a/**/b/**", "a/x/b/y/z", true},
		{"a/**/b/**", "a/x/b_extra/y", false},
		// Multiple /**/
		{"a/**/b/**/c", "a/b/c", true},
		{"a/**/b/**/c", "a/1/2/b/3/c", true},
		{"a/**/b/**/c", "a/1/2/b/3/d", false},
		// Wildcard before /**/ and after /**/
		{"*/models/**/model.yaml", "x/models/qwen/model.yaml", true},
		{"*/models/**/model.yaml", "x/y/models/qwen/model.yaml", false},
		{"a/**/b/*", "a/x/b/file.go", true},
		{"a/**/b/*", "a/x/b/sub/file.go", false},
		// Leading **/ and bare **
		{"**/model.yaml", "model.yaml", true},
		{"**/model.yaml", "a/b/model.yaml", true},
		{"**/model.yaml", "a/b/other.yaml", false},
		{"**", "a/b/c", true},
		// Trailing /** boundary
		{"a/**", "a", true},
		{"a/**", "a/x/y", true},
		{"a/**", "a_extra/x", false},
		// Leading slash mismatch: absolute glob must not match relative path
		{"/**/model.yaml", "/a/model.yaml", true},
		{"/**/model.yaml", "a/model.yaml", false},
	}
	for _, tc := range cases {
		if got := matchGlob(tc.glob, tc.name); got != tc.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tc.glob, tc.name, got, tc.want)
		}
	}
}

func TestRealRulesRequireDecisionRecordForTemplatesAndRunnerImages(t *testing.T) {
	raw, err := os.ReadFile("../change-record-rules.txt")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := parseRules(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	modelYAML := "internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1214/model.yaml"
	matrixYAML := "build/runner-images/matrix.yaml"
	readme := "internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1214/README.en.md"
	testFile := "internal/server/inferencecatalog/seed/hygon_sglang_test.go"

	contract, decision := classify(rules, []string{modelYAML, matrixYAML, readme, testFile})
	if len(contract) != 0 {
		t.Fatalf("unexpected contract triggers: %v", contract)
	}
	if len(decision) != 2 || decision[0] != modelYAML || decision[1] != matrixYAML {
		t.Fatalf("decision = %v, want [%s %s]", decision, modelYAML, matrixYAML)
	}
}

func mustRules(t *testing.T) string {
	t.Helper()
	return `# comment
contract	internal/server/api/errors.go
decision	internal/agent/modelsync/**
`
}
