package inferenceapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A chat operation may declare that its service answers only a message with
// an inline image; nothing else may, and a contract stored before the field
// existed still means a plain chat.
func TestRequiresInlineImageDeclaration(t *testing.T) {
	normalized, err := NormalizeContract(Contract{Operations: []Operation{{Type: OperationChat, RequiresInlineImage: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if operation := normalized.Operations[0]; !operation.RequiresInlineImage || operation.Endpoint != "/v1/chat/completions" || operation.Mode != "stream" {
		t.Fatalf("normalized = %+v", operation)
	}
	for _, definition := range Definitions() {
		if definition.Type == OperationChat {
			continue
		}
		_, err := NormalizeContract(Contract{Operations: []Operation{{Type: definition.Type, RequiresInlineImage: true}}})
		if err == nil || !strings.Contains(err.Error(), "requires_inline_image is only valid for openai.chat") {
			t.Errorf("%s: err = %v", definition.Type, err)
		}
	}
	if _, _, err := NormalizeModelConfig([]Operation{{Type: OperationEmbeddings, RequiresInlineImage: true}}, nil); err == nil {
		t.Error("the model API accepted the declaration on an embedding operation")
	}

	var stored Contract
	if err := json.Unmarshal([]byte(`{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream","request_encoding":"json","inputs":[]}]}`), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Operations[0].RequiresInlineImage {
		t.Fatal("a contract stored without the field requires an image")
	}
	encoded, _ := json.Marshal(normalized.Operations[0])
	var back Operation
	if err := json.Unmarshal(encoded, &back); err != nil || !back.RequiresInlineImage || !strings.Contains(string(encoded), `"requires_inline_image":true`) {
		t.Fatalf("round trip = %s, %v", encoded, err)
	}
	encoded, _ = json.Marshal(Operation{Type: OperationChat})
	if strings.Contains(string(encoded), "requires_inline_image") {
		t.Fatalf("an undeclared requirement is written: %s", encoded)
	}

	var declared Operation
	decoder := yaml.NewDecoder(strings.NewReader("type: openai.chat\nrequires_inline_image: true\n"))
	decoder.KnownFields(true)
	if err := decoder.Decode(&declared); err != nil || !declared.RequiresInlineImage {
		t.Fatalf("catalog YAML = %+v, %v", declared, err)
	}
	written, err := yaml.Marshal(Operation{Type: OperationChat})
	if err != nil || strings.Contains(string(written), "requires_inline_image") {
		t.Fatalf("catalog YAML of a plain chat = %s, %v", written, err)
	}
}

// chatBody is the part of a chat request the example states: one user
// message whose content is either a text or a list of typed parts.
type chatBody struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

type chatPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

// The example of a chat that requires an inline image is the standard OpenAI
// multimodal message: a text part and one image_url part whose data URL is a
// real PNG. A service that decodes the picture, and an image processor that
// refuses one narrower than a merged patch, both take it.
func TestChatExampleCarriesADecodableInlineImageWhenRequired(t *testing.T) {
	for _, mode := range []string{"stream", "sync"} {
		example, err := BuildExample(Operation{Type: OperationChat, Mode: mode, RequiresInlineImage: true}, "svc")
		if err != nil {
			t.Fatal(err)
		}
		if example.Request.Method != "POST" || example.Request.Endpoint != "/v1/chat/completions" || example.Request.ContentType != "application/json" || example.Request.Form != nil {
			t.Fatalf("%s request = %+v", mode, example.Request)
		}
		var body chatBody
		if err := json.Unmarshal(example.Request.Body, &body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "svc" || body.Stream != (mode == "stream") || len(body.Messages) != 1 || body.Messages[0].Role != "user" {
			t.Fatalf("%s body = %s", mode, example.Request.Body)
		}
		var parts []chatPart
		if err := json.Unmarshal(body.Messages[0].Content, &parts); err != nil {
			t.Fatalf("%s content is not a list of parts: %v\n%s", mode, err, body.Messages[0].Content)
		}
		if len(parts) != 2 || parts[0].Type != "text" || parts[0].Text != "Describe this image." || parts[0].ImageURL != nil ||
			parts[1].Type != "image_url" || parts[1].ImageURL == nil || parts[1].Text != "" {
			t.Fatalf("%s parts = %s", mode, body.Messages[0].Content)
		}
		encoded, inline := strings.CutPrefix(parts[1].ImageURL.URL, "data:image/png;base64,")
		if !inline {
			t.Fatalf("%s image is not an inline PNG data URL: %s", mode, parts[1].ImageURL.URL)
		}
		// Strict, as the adapters decode it (base64.b64decode(validate=True)).
		raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil {
			t.Fatalf("%s image base64: %v", mode, err)
		}
		picture, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s image does not decode as PNG: %v", mode, err)
		}
		// 28 px is the merged patch of the 14x2 layout, 32 px that of 16x2.
		if size := picture.Bounds().Size(); size.X != 32 || size.Y != 32 {
			t.Fatalf("%s image is %dx%d, want 32x32", mode, size.X, size.Y)
		}
		if !strings.Contains(example.Curl, "--data '"+string(example.Request.Body)+"'") {
			t.Fatalf("%s curl does not send the body:\n%s", mode, example.Curl)
		}
		if !strings.Contains(example.Python, `"url": "`+parts[1].ImageURL.URL+`"`) || !strings.Contains(example.Python, `"text": "Describe this image."`) {
			t.Fatalf("%s python does not send the parts:\n%s", mode, example.Python)
		}
	}
}

// A chat that declares no such requirement keeps the text-only example,
// byte for byte.
func TestChatExampleStaysTextOnlyWithoutTheRequirement(t *testing.T) {
	example, err := BuildExample(Operation{Type: OperationChat}, "svc")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(example.Request.Body), `{"messages":[{"content":"Hello","role":"user"}],"model":"svc","stream":true}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
	if strings.Contains(example.Curl+example.Python, "image_url") {
		t.Fatalf("a plain chat example sends an image:\n%s\n%s", example.Curl, example.Python)
	}
}
