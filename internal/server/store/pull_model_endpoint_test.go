package store

import (
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// --model-endpoint becomes one site rule per hub that never reaches the hub;
// running it again adds nothing, and a hub the operator already wrote a rule
// for keeps it.
func TestModelEndpointBecomesSiteRulesOnce(t *testing.T) {
	st, err := Open(memdb.DSN(t, "store_model_endpoint_rules"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	operator, err := st.CreatePullSourceRule(PullSourceRuleSpec{Match: "https://modelscope.cn", Endpoints: []string{"https://ms.corp"}, AllowUpstream: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.EnsureModelEndpointRules(" http://127.0.0.1:8090/ ", "https://huggingface.co", "https://modelscope.cn"); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := st.PullSourceRules()
	if err != nil || len(rules) != 2 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
	if rules[0].ID != operator.ID || rules[0].Endpoints[0] != "https://ms.corp" {
		t.Fatalf("the operator's ModelScope rule changed: %+v", rules[0])
	}
	hf := rules[1]
	if hf.Match != "https://huggingface.co" || !reflect.DeepEqual(hf.Endpoints, []string{"http://127.0.0.1:8090"}) || hf.AllowUpstream || !hf.ControlPlane || len(hf.Requirements) != 0 {
		t.Fatalf("hugging face rule = %+v", hf)
	}
	if err := st.EnsureModelEndpointRules("hf-mirror.example", "https://huggingface.co"); err == nil {
		t.Fatal("an endpoint that is not a URL was accepted")
	}
}
