package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// translationExampleContent is the content of a chat example that declares
// one language-coded text part, as it reads on the wire.
const translationExampleContent = `[{"type":"text","text":"Hello","source_lang_code":"en","target_lang_code":"zh"}]`

// What a client of the template API reads for a chat operation that declares
// its example content: the declared parts as the content of the one user
// message, in the structured request and in both snippets.
func TestTemplateUsageExampleSendsTheDeclaredContentParts(t *testing.T) {
	raw := `{"health_endpoint":"/health","operations":[
		{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream",
			"example_content":[{"type":"text","source_lang_code":"en","target_lang_code":"zh","text":"Hello"}]}]}`
	var contract *dto.APIContract
	if err := json.Unmarshal([]byte(raw), &contract); err != nil {
		t.Fatal(err)
	}
	enrichTemplateAPIContract(contract, json.RawMessage(raw))
	recorder := httptest.NewRecorder()
	writeJSON(recorder, http.StatusOK, contract)
	var wire struct {
		Operations []struct {
			Type    string      `json:"type"`
			Example wireExample `json:"example"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &wire); err != nil || len(wire.Operations) != 1 {
		t.Fatalf("wire = %s, %v", recorder.Body.String(), err)
	}
	wantTranslationExample(t, "declared", wire.Operations[0].Example)
}

// wantTranslationExample holds a chat example read off the wire to the one
// language-coded text part, in its request and in both snippets.
func wantTranslationExample(t *testing.T, name string, example wireExample) {
	t.Helper()
	if content := wireChatContent(t, example, "<served-model>"); string(content) != translationExampleContent {
		t.Fatalf("%s content = %s, want %s", name, content, translationExampleContent)
	}
	body := `{"messages":[{"content":` + translationExampleContent + `,"role":"user"}],"model":"<served-model>","stream":true}`
	if len(example.FollowUps) != 0 || !strings.HasSuffix(example.Curl, "  --data '"+body+"'") {
		t.Fatalf("%s curl:\n%s", name, example.Curl)
	}
	payload := `            "content": [
                {
                    "type": "text",
                    "text": "Hello",
                    "source_lang_code": "en",
                    "target_lang_code": "zh"
                }
            ],
            "role": "user"`
	if !strings.Contains(example.Python, "payload = json.loads(r'''\n") ||
		!strings.Contains(example.Python, payload) || !strings.Contains(example.Python, `"stream": true`) ||
		!strings.Contains(example.Python, `requests.post(base_url + "/v1/chat/completions", headers=headers, json=payload)`) {
		t.Fatalf("%s python:\n%s", name, example.Python)
	}
}

// The template page of both TranslateGemma models, read as a client reads
// it: the built-in catalog goes into the store the way the server loads it,
// and each NVIDIA spec shows the English to Chinese example with its one
// language-coded part. PPU specs use their adapted template and publish
// per-turn language arguments with English to Spanish defaults.
func TestTranslateGemmaTemplateDetailShowsTheLanguageCodedExample(t *testing.T) {
	catalog, err := seed.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	database, err := store.Open(filepath.Join(t.TempDir(), "catalog.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	want := map[string]int{"google/translategemma-4b-it": 2, "google/translategemma-27b-it": 3}
	var builtin []inferencecatalog.InferenceModel
	for _, model := range catalog.Models {
		if _, ok := want[model.ModelID]; ok {
			builtin = append(builtin, model)
		}
	}
	rows, err := inferencecatalog.ToFlatStoreModels(inferencecatalog.FlatCatalog{Models: builtin})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ReconcileInferenceCatalog(rows); err != nil {
		t.Fatal(err)
	}
	handler := &apiHandlers{d: Deps{Store: database}}
	for modelID, specs := range want {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("*", modelID)
		recorder := httptest.NewRecorder()
		handler.getInferenceTemplate(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/model/"+modelID, nil).WithContext(context.WithValue(context.Background(), chi.RouteCtxKey, rctx)))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s detail = %d: %s", modelID, recorder.Code, recorder.Body.String())
		}
		var wire struct {
			Specs []struct {
				Name string `json:"name"`
				API  struct {
					Operations []struct {
						Type    string      `json:"type"`
						Example wireExample `json:"example"`
					} `json:"operations"`
				} `json:"api"`
			} `json:"specs"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		if len(wire.Specs) != specs {
			t.Fatalf("%s detail shows %d specs, want %d", modelID, len(wire.Specs), specs)
		}
		for _, spec := range wire.Specs {
			if len(spec.API.Operations) != 1 || spec.API.Operations[0].Type != "openai.chat" {
				t.Fatalf("%s/%s operations = %+v", modelID, spec.Name, spec.API.Operations)
			}
			op := spec.API.Operations[0]
			if strings.Contains(spec.Name, "-ppu-") {
				var body struct {
					Model    string
					Stream   bool
					Messages []struct{ Role, Content string }
					Kwargs   map[string]string `json:"chat_template_kwargs"`
				}
				if err := json.Unmarshal(op.Example.Request["body"], &body); err != nil {
					t.Fatal(err)
				}
				if body.Model != "<served-model>" || !body.Stream || len(body.Messages) != 1 ||
					body.Messages[0].Role != "user" || body.Messages[0].Content != "Hello" ||
					body.Kwargs["source_lang_code"] != "en" || body.Kwargs["target_lang_code"] != "es" {
					t.Fatalf("%s/%s PPU example = %s", modelID, spec.Name, op.Example.Request["body"])
				}
				if !strings.Contains(op.Example.Curl, `"chat_template_kwargs":{"source_lang_code":"en","target_lang_code":"es"}`) ||
					!strings.Contains(op.Example.Python, `"target_lang_code": "es"`) {
					t.Fatalf("%s/%s snippets lost language defaults", modelID, spec.Name)
				}
				continue
			}
			wantTranslationExample(t, modelID+"/"+spec.Name, op.Example)
		}
	}
}
