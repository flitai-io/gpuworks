package seed

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
)

// translateGemmaSpecs are the TranslateGemma templates and how many specs
// each has. NVIDIA specs use the content-part example below. PPU specs
// use the adapted chat template and are checked in the runtime contract tests.
var translateGemmaSpecs = map[string]int{
	"google/translategemma-4b-it":  2,
	"google/translategemma-27b-it": 3,
}

func jsonKeys(object map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// The NVIDIA examples for both TranslateGemma models specify English to
// Chinese translation in one text part. Check that the structured request
// and both snippets send the same content and language codes.
//
//	go test -count=1 -v -run '^TestTranslateGemmaChatExampleSendsOneLanguageCodedTextPart$' ./internal/server/inferencecatalog/seed
func TestTranslateGemmaChatExampleSendsOneLanguageCodedTextPart(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	const wantContent = `[{"type":"text","text":"Hello","source_lang_code":"en","target_lang_code":"zh"}]`
	const wantBody = `{"messages":[{"content":` + wantContent + `,"role":"user"}],"model":"<served-model>","stream":true}`
	found := map[string]int{}
	for _, model := range catalog.Models {
		if _, ok := translateGemmaSpecs[model.ModelID]; !ok {
			continue
		}
		for _, spec := range model.Specs {
			found[model.ModelID]++
			name := model.ModelID + "/" + spec.Name
			chat := specOperation(t, model.ModelID, spec, inferenceapi.OperationChat)
			// PPU profiles preserve language pairs through user_turn_kwargs.
			// Their request defaults and generated examples are covered separately.
			if chat.UserTurnKwargs != nil {
				continue
			}
			if chat.Endpoint != "/v1/chat/completions" || chat.Mode != "stream" {
				t.Fatalf("%s operation = %+v", name, chat)
			}
			example, err := inferenceapi.BuildExample(chat, exampleModel)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}

			// The structured request, key by key: nothing but the model, the
			// stream switch and one user message.
			request := example.Request
			if request.Method != "POST" || request.Endpoint != "/v1/chat/completions" || request.ContentType != "application/json" || request.Form != nil || len(example.FollowUps) != 0 {
				t.Errorf("%s request = %+v, follow-ups = %+v", name, request, example.FollowUps)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(request.Body, &body); err != nil {
				t.Fatalf("%s body = %s, %v", name, request.Body, err)
			}
			if got, want := jsonKeys(body), []string{"messages", "model", "stream"}; !reflect.DeepEqual(got, want) {
				t.Errorf("%s body keys = %v, want %v", name, got, want)
			}
			if string(body["model"]) != `"<served-model>"` || string(body["stream"]) != "true" {
				t.Errorf("%s body = %s", name, request.Body)
			}
			var messages []map[string]json.RawMessage
			if err := json.Unmarshal(body["messages"], &messages); err != nil || len(messages) != 1 {
				t.Fatalf("%s messages = %s, %v", name, body["messages"], err)
			}
			if got, want := jsonKeys(messages[0]), []string{"content", "role"}; !reflect.DeepEqual(got, want) || string(messages[0]["role"]) != `"user"` {
				t.Errorf("%s message = %s", name, body["messages"])
			}
			// The content has one text part with both language codes.
			var parts []map[string]json.RawMessage
			if err := json.Unmarshal(messages[0]["content"], &parts); err != nil {
				t.Fatalf("%s content is not a list of parts: %s, %v", name, messages[0]["content"], err)
			}
			if len(parts) != 1 {
				t.Fatalf("%s content has %d parts, want exactly one: %s", name, len(parts), messages[0]["content"])
			}
			if got, want := jsonKeys(parts[0]), []string{"source_lang_code", "target_lang_code", "text", "type"}; !reflect.DeepEqual(got, want) {
				t.Errorf("%s part keys = %v, want %v", name, got, want)
			}
			for key, want := range map[string]string{"type": `"text"`, "source_lang_code": `"en"`, "target_lang_code": `"zh"`, "text": `"Hello"`} {
				if got := string(parts[0][key]); got != want {
					t.Errorf("%s part %s = %s, want %s", name, key, got, want)
				}
			}
			if got := string(request.Body); got != wantBody {
				t.Errorf("%s body = %s\nwant   %s", name, got, wantBody)
			}

			// The curl snippet sends that body, byte for byte.
			wantCurl := "curl -X POST \"$GPUWORKS_URL/v1/chat/completions\" \\\n  -H \"Authorization: Bearer $GPUWORKS_API_KEY\" \\\n  -H \"Content-Type: application/json\" \\\n  --data '" + wantBody + "'"
			if example.Curl != wantCurl {
				t.Errorf("%s curl:\n%s\nwant:\n%s", name, example.Curl, wantCurl)
			}

			// The Python snippet posts the same JSON body to the chat endpoint.
			_, after, assigned := strings.Cut(example.Python, "\npayload = json.loads(r'''\n")
			payload, rest, sent := strings.Cut(after, "\n''')\nresponse = requests.post(base_url + \"/v1/chat/completions\", headers=headers, json=payload)\n")
			if !assigned || !sent || !strings.HasPrefix(rest, "response.raise_for_status()") {
				t.Fatalf("%s python does not post a payload to the chat endpoint:\n%s", name, example.Python)
			}
			var posted, stated any
			if err := json.Unmarshal([]byte(payload), &posted); err != nil {
				t.Fatalf("%s python payload: %v\n%s", name, err, payload)
			}
			if err := json.Unmarshal(request.Body, &stated); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(posted, stated) {
				t.Errorf("%s python payload:\n%s\nis not the request %s", name, payload, request.Body)
			}

			// Without the declaration the example sends the generic text.
			undeclared := chat
			undeclared.ExampleContent = nil
			generic, err := inferenceapi.BuildExample(undeclared, exampleModel)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got := string(chatExampleContent(t, name, generic)); got != `"Hello"` {
				t.Errorf("%s without the declaration sends %s, want the generic text", name, got)
			}
		}
	}
	if !reflect.DeepEqual(found, translateGemmaSpecs) {
		t.Fatalf("checked TranslateGemma specs %v, want %v", found, translateGemmaSpecs)
	}
}
