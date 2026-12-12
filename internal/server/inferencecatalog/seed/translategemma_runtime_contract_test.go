package seed

import (
	"slices"
	"testing"
)

// TranslateGemma's chat template reads source_lang_code and target_lang_code
// off the one content part of the user message. Left to detect the format,
// vLLM takes that template for one that wants a text ("Detected the chat
// template content format to be 'string'") and hands it the parts joined
// into a string, so every request is answered 400, the declared example
// included: measured with the 4B and the 27B weights on vLLM 0.30 and 0.34.
// Each spec therefore starts the engine with --chat-template-content-format
// openai, which passes the parts through as sent. The PPU 27B spec was the
// one without it.
func TestTranslateGemmaUsesOpenAIContentParts(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, model := range catalog.Models {
		if _, ok := translateGemmaSpecs[model.ModelID]; !ok {
			continue
		}
		for _, spec := range model.Specs {
			found[model.ModelID]++
			if spec.Engine != "vllm" {
				t.Errorf("%s/%s engine = %q; the content format flag below is vLLM's", model.ModelID, spec.Name, spec.Engine)
				continue
			}
			index := slices.Index(spec.Args, "--chat-template-content-format")
			if index < 0 || index+1 >= len(spec.Args) || spec.Args[index+1] != "openai" {
				t.Errorf("%s/%s args = %v, want --chat-template-content-format openai", model.ModelID, spec.Name, spec.Args)
			}
			if slices.Index(spec.Args[index+1:], "--chat-template-content-format") >= 0 {
				t.Errorf("%s/%s args = %v state the content format twice", model.ModelID, spec.Name, spec.Args)
			}
		}
	}
	for modelID, want := range translateGemmaSpecs {
		if found[modelID] != want {
			t.Errorf("%s has %d specs, want %d", modelID, found[modelID], want)
		}
	}
}
