package dto

import (
	"encoding/json"
	"testing"
)

func TestBundleRequestExplicitlyOptsIntoRawContents(t *testing.T) {
	const wire = `{"deployment_ids":[7],"include_request_bodies":true}`
	var chosen DiagnosticsBundleStart
	if err := json.Unmarshal([]byte(wire), &chosen); err != nil || !chosen.IncludeRequestBodies || len(chosen.DeploymentIDs) != 1 || chosen.DeploymentIDs[0] != 7 {
		t.Fatalf("wire decode: %+v %v", chosen, err)
	}
	got, err := json.Marshal(chosen)
	if err != nil || string(got) != wire {
		t.Fatalf("wire encode: %s, %v", got, err)
	}
	var older DiagnosticsBundleStart
	if err := json.Unmarshal([]byte(`{"deployment_ids":[7]}`), &older); err != nil || older.IncludeRequestBodies {
		t.Fatalf("default includes raw exchanges: %+v %v", older, err)
	}
}

func TestBundleHistoryShowsRequestBodyConsent(t *testing.T) {
	for _, tc := range []struct {
		bundle DiagnosticsBundle
		want   string
	}{
		{DiagnosticsBundle{}, "false"},
		{DiagnosticsBundle{IncludeRequestBodies: true}, "true"},
	} {
		data, err := json.Marshal(DiagnosticsBundles{Bundles: []DiagnosticsBundle{tc.bundle}})
		if err != nil {
			t.Fatal(err)
		}
		var history struct {
			Bundles []map[string]json.RawMessage `json:"bundles"`
		}
		if err := json.Unmarshal(data, &history); err != nil {
			t.Fatal(err)
		}
		if got := string(history.Bundles[0]["include_request_bodies"]); got != tc.want {
			t.Fatalf("history records consent as %q, want %q", got, tc.want)
		}
	}
}
