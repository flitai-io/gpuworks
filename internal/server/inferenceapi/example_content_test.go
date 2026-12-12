package inferenceapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// translationPart is a content part of the kind TranslateGemma's chat
// template takes: a text that names the languages it is translated between.
func translationPart(source, target, text string) ExampleContentPart {
	return ExampleContentPart{Type: "text", Text: text, SourceLangCode: source, TargetLangCode: target}
}

// A chat operation may declare the content of its example message as text
// parts; nothing else may. It is one of three declarations of that content,
// so it stands alone; each part is a text with something to send, and names
// both language codes or neither. A contract stored before the field existed
// still means a plain chat.
func TestExampleContentDeclaration(t *testing.T) {
	declared := []ExampleContentPart{translationPart("en", "zh", "Hello")}
	normalized, err := NormalizeContract(Contract{Operations: []Operation{{Type: OperationChat, ExampleContent: declared}}})
	if err != nil {
		t.Fatal(err)
	}
	if operation := normalized.Operations[0]; !reflect.DeepEqual(operation.ExampleContent, declared) || operation.Endpoint != "/v1/chat/completions" || operation.Mode != "stream" {
		t.Fatalf("normalized = %+v", operation)
	}
	// The normalized operation holds its own copy, with the codes trimmed and
	// the text as written.
	source := []ExampleContentPart{translationPart(" en ", "zh\n", " Hello\n")}
	copied, err := NormalizeContract(Contract{Operations: []Operation{{Type: OperationChat, ExampleContent: source}}})
	if err != nil {
		t.Fatal(err)
	}
	source[0].TargetLangCode = "de"
	if want := []ExampleContentPart{translationPart("en", "zh", " Hello\n")}; !reflect.DeepEqual(copied.Operations[0].ExampleContent, want) {
		t.Fatalf("normalized copy = %+v, want %+v", copied.Operations[0].ExampleContent, want)
	}

	for _, definition := range Definitions() {
		if definition.Type == OperationChat {
			continue
		}
		_, err := NormalizeContract(Contract{Operations: []Operation{{Type: definition.Type, ExampleContent: declared}}})
		if err == nil || !strings.Contains(err.Error(), "example_content is only valid for openai.chat") {
			t.Errorf("%s: err = %v", definition.Type, err)
		}
	}
	if _, _, err := NormalizeModelConfig([]Operation{{Type: OperationCompletions, ExampleContent: declared}}, nil); err == nil {
		t.Error("the model API accepted the declaration on a completion operation")
	}

	for _, tc := range []struct {
		name      string
		operation Operation
		want      string
	}{
		{"with a message text", Operation{Type: OperationChat, ExampleContent: declared, ExampleInput: map[string]string{ChatExampleInput: "Hello"}},
			"example_content and example_input.message both state the example message"},
		{"with a required image", Operation{Type: OperationChat, ExampleContent: declared, RequiresInlineImage: true},
			"example_content and requires_inline_image both state the example message"},
		{"a part without a type", Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{{Text: "Hello"}}},
			"example_content[0].type must be text"},
		{"a part of another type", Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{translationPart("en", "zh", "Hello"), {Type: "image_url", Text: "Hello"}}},
			"example_content[1].type must be text"},
		{"a part without a text", Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{{Type: "text", SourceLangCode: "en", TargetLangCode: "zh"}}},
			"example_content[0].text must not be empty"},
		{"a part whose text is blank", Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{translationPart("en", "zh", " \n")}},
			"example_content[0].text must not be empty"},
		// TranslateGemma answered 400 to a part that names the target alone.
		{"a part that names the target alone", Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{translationPart("", "zh", "Hello")}},
			"example_content[0] must name both source_lang_code and target_lang_code, or neither"},
		{"a part that names the source alone", Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{translationPart("en", " ", "Hello")}},
			"example_content[0] must name both source_lang_code and target_lang_code, or neither"},
	} {
		if _, err := NormalizeContract(Contract{Operations: []Operation{tc.operation}}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
		// An example is not built from a declaration that does not hold.
		if _, err := BuildExample(tc.operation, "svc"); err == nil {
			t.Errorf("%s: an example was built", tc.name)
		}
	}

	// An empty list declares nothing, on any operation.
	for _, operationType := range []string{OperationChat, OperationEmbeddings} {
		empty, err := NormalizeContract(Contract{Operations: []Operation{{Type: operationType, ExampleContent: []ExampleContentPart{}}}})
		if err != nil || empty.Operations[0].ExampleContent != nil {
			t.Errorf("%s with an empty list = %+v, %v", operationType, empty.Operations, err)
		}
	}

	var stored Contract
	if err := json.Unmarshal([]byte(`{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream","request_encoding":"json","inputs":[]}]}`), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Operations[0].ExampleContent != nil {
		t.Fatal("a contract stored without the field declares content")
	}
	encoded, _ := json.Marshal(normalized.Operations[0])
	var back Operation
	if err := json.Unmarshal(encoded, &back); err != nil || !reflect.DeepEqual(back.ExampleContent, declared) ||
		!strings.Contains(string(encoded), `"example_content":[{"type":"text","text":"Hello","source_lang_code":"en","target_lang_code":"zh"}]`) {
		t.Fatalf("round trip = %s, %v", encoded, err)
	}
	encoded, _ = json.Marshal(Operation{Type: OperationChat})
	if strings.Contains(string(encoded), "example_content") {
		t.Fatalf("an undeclared content is written: %s", encoded)
	}
	// A part without language codes is written without them.
	encoded, _ = json.Marshal(ExampleContentPart{Type: "text", Text: "Hello"})
	if string(encoded) != `{"type":"text","text":"Hello"}` {
		t.Fatalf("a part without language codes = %s", encoded)
	}

	// The catalog spelling, block and flow, as the built-in templates use
	// both, read the way the catalog is: unknown keys refused.
	strict := func(document string) (Operation, error) {
		var written Operation
		decoder := yaml.NewDecoder(strings.NewReader(document))
		decoder.KnownFields(true)
		return written, decoder.Decode(&written)
	}
	for _, document := range []string{
		"type: openai.chat\nexample_content:\n- type: text\n  source_lang_code: en\n  target_lang_code: zh\n  text: Hello\n",
		"{type: openai.chat, example_content: [{type: text, source_lang_code: en, target_lang_code: zh, text: Hello}]}\n",
	} {
		written, err := strict(document)
		if err != nil || !reflect.DeepEqual(written.ExampleContent, declared) {
			t.Fatalf("catalog YAML %q = %+v, %v", document, written, err)
		}
		if _, err := NormalizeContract(Contract{Operations: []Operation{written}}); err != nil {
			t.Fatalf("catalog YAML %q: %v", document, err)
		}
	}
	plain, err := yaml.Marshal(Operation{Type: OperationChat})
	if err != nil || strings.Contains(string(plain), "example_content") {
		t.Fatalf("catalog YAML of a plain chat = %s, %v", plain, err)
	}
	written, err := yaml.Marshal(Operation{Type: OperationChat, ExampleContent: declared})
	if err != nil || !strings.Contains(string(written), "example_content:\n    - type: text\n      text: Hello\n      source_lang_code: en\n      target_lang_code: zh\n") {
		t.Fatalf("catalog YAML of the declaration = %s, %v", written, err)
	}
	// A misspelt key, or a part that is a text and not a mapping, is refused
	// where the catalog is read.
	for _, document := range []string{
		"type: openai.chat\nexample_content:\n- type: text\n  source_lang: en\n  target_lang_code: zh\n  text: Hello\n",
		"type: openai.chat\nexample_content: [Hello]\n",
	} {
		if written, err := strict(document); err == nil {
			t.Errorf("catalog YAML %q was read as %+v", document, written.ExampleContent)
		}
	}
}

// The example of a chat that declares its content sends those parts as the
// content of its one user message, in the structured request and in both
// snippets, whichever mode it runs in. The request defaults stay beside it.
func TestChatExampleSendsTheDeclaredContentParts(t *testing.T) {
	for _, tc := range []struct{ mode, stream, python string }{
		{"stream", "true", "True"},
		{"sync", "false", "False"},
	} {
		example, err := BuildExample(Operation{
			Type: OperationChat, Mode: tc.mode,
			ExampleContent:  []ExampleContentPart{translationPart("en", "zh", "Hello")},
			RequestDefaults: map[string]any{"temperature": float64(0)},
		}, "svc")
		if err != nil {
			t.Fatal(err)
		}
		if example.Request.Method != "POST" || example.Request.Endpoint != "/v1/chat/completions" || example.Request.ContentType != "application/json" || example.Request.Form != nil || len(example.FollowUps) != 0 {
			t.Fatalf("%s request = %+v", tc.mode, example.Request)
		}
		wantBody := `{"messages":[{"content":[{"type":"text","text":"Hello","source_lang_code":"en","target_lang_code":"zh"}],"role":"user"}],"model":"svc","stream":` + tc.stream + `,"temperature":0}`
		if got := string(example.Request.Body); got != wantBody {
			t.Fatalf("%s body = %s\nwant   %s", tc.mode, got, wantBody)
		}
		wantCurl := "curl -X POST \"$GPUWORKS_URL/v1/chat/completions\" \\\n  -H \"Authorization: Bearer $GPUWORKS_API_KEY\" \\\n  -H \"Content-Type: application/json\" \\\n  --data '" + wantBody + "'"
		if example.Curl != wantCurl {
			t.Fatalf("%s curl:\n%s\nwant:\n%s", tc.mode, example.Curl, wantCurl)
		}
		wantPayload := `{
    "messages": [
        {
            "content": [
                {
                    "type": "text",
                    "text": "Hello",
                    "source_lang_code": "en",
                    "target_lang_code": "zh"
                }
            ],
            "role": "user"
        }
    ],
    "model": "svc",
    "stream": ` + tc.python + `,
    "temperature": 0
}`
		if got := pythonPayload(t, example.Python); got != wantPayload {
			t.Fatalf("%s python payload:\n%s\nwant:\n%s", tc.mode, got, wantPayload)
		}
		if !strings.Contains(example.Python, `response = requests.post(base_url + "/v1/chat/completions", headers=headers, json=payload)`) {
			t.Fatalf("%s python does not send the payload:\n%s", tc.mode, example.Python)
		}
	}
}

// The parts are sent as declared: every part in its order, each with the
// fields it states and no other, its text as written. Text outside ASCII
// stays readable, and a quote that would end the shell string of the curl
// snippet is escaped there only.
func TestChatExampleKeepsTheDeclaredContentPartsAsWritten(t *testing.T) {
	example, err := BuildExample(Operation{Type: OperationChat, ExampleContent: []ExampleContentPart{
		translationPart("zh", "en", "今天的会议改到下午三点。<不要翻译> it's"),
		{Type: "text", Text: "Second part\n"},
	}}, "svc")
	if err != nil {
		t.Fatal(err)
	}
	var body chatBody
	if err := json.Unmarshal(example.Request.Body, &body); err != nil || len(body.Messages) != 1 || body.Messages[0].Role != "user" {
		t.Fatalf("body = %s, %v", example.Request.Body, err)
	}
	// The second part names no language, so it carries no language key.
	wantContent := `[{"type":"text","text":"今天的会议改到下午三点。<不要翻译> it's","source_lang_code":"zh","target_lang_code":"en"},{"type":"text","text":"Second part\n"}]`
	if got := string(body.Messages[0].Content); got != wantContent {
		t.Fatalf("content = %s\nwant      %s", got, wantContent)
	}
	// In the shell the body is one single-quoted string, so its quote is
	// closed, escaped and reopened; undone, the snippet sends the body.
	_, data, found := strings.Cut(example.Curl, "--data '")
	data, closed := strings.CutSuffix(data, "'")
	if !found || !closed || strings.ReplaceAll(data, `'\''`, `'`) != string(example.Request.Body) || !strings.Contains(data, `it'\''s`) {
		t.Fatalf("curl does not send the body:\n%s", example.Curl)
	}
	for _, want := range []string{`"text": "今天的会议改到下午三点。<不要翻译> it's"`, `"text": "Second part\n"`, `"source_lang_code": "zh"`, `"target_lang_code": "en"`} {
		if !strings.Contains(example.Python, want) {
			t.Errorf("python lacks %s:\n%s", want, example.Python)
		}
	}
	if strings.Count(example.Python, "lang_code") != 2 {
		t.Errorf("python states a language code the second part does not declare:\n%s", example.Python)
	}
}
