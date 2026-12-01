package nerdctl

import "testing"

func TestParseWorkloadInspectionReadsLabels(t *testing.T) {
	got, err := parseWorkloadInspection([]byte(`{"Id":"id","Image":"sha256:x","Config":{"Labels":{"ai.gpuworks.app-instance":"app-0123456789ab"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.Labels["ai.gpuworks.app-instance"] != "app-0123456789ab" {
		t.Fatalf("labels = %v", got.Labels)
	}
}
