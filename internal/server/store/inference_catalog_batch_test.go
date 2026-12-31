package store

import (
	"testing"
	"time"
)

// A reconcile reads and writes a model's specs together. The rows come out as
// one at a time would leave them: a model whose ID differs only in case is the
// stored one, kept specs keep their keys, omitted ones go, and a batch mixes
// specs with and without the columns that have defaults.
func TestReconcileInferenceCatalogKeepsAndAddsSpecsTogether(t *testing.T) {
	st := newTestStore(t)
	t.Cleanup(func() { _ = st.Close() })
	spec := func(name string, cpu int64) InferenceSpecRow {
		return InferenceSpecRow{Name: name, Engine: "vllm", Image: "acme/" + name, Quantization: "fp16", WeightSources: "[]", GPUs: "{}", CPULimitMillis: cpu}
	}
	reconcile := func(id string, specs ...InferenceSpecRow) {
		t.Helper()
		if err := st.ReconcileInferenceCatalog([]InferenceModel{{ModelID: id, Specs: specs}}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() (InferenceModel, map[string]InferenceSpecRow) {
		t.Helper()
		var models []InferenceModel
		if err := st.db.Preload("Specs").Where("model_id = ?", "acme/batch").Find(&models).Error; err != nil || len(models) != 1 {
			t.Fatalf("models = %+v, %v; want one", models, err)
		}
		byName := map[string]InferenceSpecRow{}
		for _, s := range models[0].Specs {
			byName[s.Name] = s
		}
		return models[0], byName
	}

	reconcile("acme/batch", spec("a", 0), spec("b", 1500), spec("c", 0))
	model, first := read()
	if len(first) != 3 || first["a"].CPULimitMillis != 0 || first["b"].CPULimitMillis != 1500 || first["a"].Source != "upstream" {
		t.Fatalf("specs = %+v", first)
	}

	time.Sleep(2 * time.Millisecond)
	reconcile(" Acme/Batch", spec("b", 2000), spec("d", 0), spec("e", 10))
	again, second := read()
	if again.ID != model.ID || !again.CreatedAt.Equal(model.CreatedAt) {
		t.Fatalf("the model was stored anew: %+v, was %+v", again, model)
	}
	if len(second) != 3 || second["b"].ID != first["b"].ID || !second["b"].CreatedAt.Equal(first["b"].CreatedAt) ||
		second["b"].CPULimitMillis != 2000 || second["d"].ID == 0 || second["e"].CPULimitMillis != 10 {
		t.Fatalf("specs after the second reconcile = %+v", second)
	}
}
