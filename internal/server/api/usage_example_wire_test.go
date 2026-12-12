package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// wireExample is an operation's usage example as a client reads it.
type wireExample struct {
	Request   map[string]json.RawMessage   `json:"request"`
	FollowUps []map[string]json.RawMessage `json:"follow_ups"`
	Curl      string                       `json:"curl"`
	Python    string                       `json:"python"`
}

func wireKeys(object map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// wireChatContent is the content of the one user message a chat example
// sends, with the request's remaining keys checked on the way.
func wireChatContent(t *testing.T, example wireExample, model string) json.RawMessage {
	t.Helper()
	if got, want := wireKeys(example.Request), []string{"body", "content_type", "endpoint", "method"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("chat request keys = %v, want %v", got, want)
	}
	if string(example.Request["method"]) != `"POST"` || string(example.Request["endpoint"]) != `"/v1/chat/completions"` || string(example.Request["content_type"]) != `"application/json"` {
		t.Fatalf("chat request = %v", example.Request)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(example.Request["body"], &body); err != nil {
		t.Fatal(err)
	}
	if got, want := wireKeys(body), []string{"messages", "model", "stream"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("chat body keys = %v, want %v", got, want)
	}
	var served string
	if err := json.Unmarshal(body["model"], &served); err != nil || served != model || string(body["stream"]) != "true" {
		t.Fatalf("chat body = %s", example.Request["body"])
	}
	var messages []map[string]json.RawMessage
	if err := json.Unmarshal(body["messages"], &messages); err != nil || len(messages) != 1 ||
		!reflect.DeepEqual(wireKeys(messages[0]), []string{"content", "role"}) || string(messages[0]["role"]) != `"user"` {
		t.Fatalf("chat messages = %s, %v", body["messages"], err)
	}
	return messages[0]["content"]
}

// wantInlineImageContent holds a chat example's content to the OpenAI
// multimodal form: a text part, then an image_url part whose URL is an inline
// PNG ("iVBORw0KGgo" is the PNG signature in base64).
func wantInlineImageContent(t *testing.T, content json.RawMessage) {
	t.Helper()
	var parts []map[string]json.RawMessage
	if err := json.Unmarshal(content, &parts); err != nil || len(parts) != 2 {
		t.Fatalf("content = %s, %v", content, err)
	}
	if !reflect.DeepEqual(wireKeys(parts[0]), []string{"text", "type"}) || string(parts[0]["type"]) != `"text"` || string(parts[0]["text"]) != `"Describe this image."` {
		t.Fatalf("text part = %s", content)
	}
	if !reflect.DeepEqual(wireKeys(parts[1]), []string{"image_url", "type"}) || string(parts[1]["type"]) != `"image_url"` {
		t.Fatalf("image part = %s", content)
	}
	var image map[string]string
	if err := json.Unmarshal(parts[1]["image_url"], &image); err != nil || len(image) != 1 || !strings.HasPrefix(image["url"], "data:image/png;base64,iVBORw0KGgo") {
		t.Fatalf("image_url = %s, %v", parts[1]["image_url"], err)
	}
}

// What a client of the template API reads as api.operations[].example: the
// multimodal message for a chat that requires an inline image, and the form
// with its prompt for a multipart video, in the structured request and in
// both snippets.
func TestTemplateUsageExampleWireShapes(t *testing.T) {
	raw := `{"health_endpoint":"/health","operations":[
		{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream","requires_inline_image":true},
		{"type":"openai.video.generate","endpoint":"/v1/videos","mode":"async","request_encoding":"multipart",
			"inputs":[{"name":"seconds","kind":"number"},{"name":"input_reference","kind":"image","encoding":"data_url"}]}]}`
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
	if err := json.Unmarshal(recorder.Body.Bytes(), &wire); err != nil || len(wire.Operations) != 2 {
		t.Fatalf("wire = %s, %v", recorder.Body.String(), err)
	}

	chat := wire.Operations[0].Example
	wantInlineImageContent(t, wireChatContent(t, chat, "<served-model>"))
	if len(chat.FollowUps) != 0 || !strings.Contains(chat.Curl, `{"image_url":{"url":"data:image/png;base64,iVBORw0KGgo`) || !strings.Contains(chat.Python, `"url": "data:image/png;base64,iVBORw0KGgo`) {
		t.Fatalf("chat snippets:\n%s\n%s", chat.Curl, chat.Python)
	}

	video := wire.Operations[1].Example
	if got, want := wireKeys(video.Request), []string{"content_type", "endpoint", "form", "method"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("video request keys = %v, want %v", got, want)
	}
	if string(video.Request["method"]) != `"POST"` || string(video.Request["endpoint"]) != `"/v1/videos"` || string(video.Request["content_type"]) != `"multipart/form-data"` {
		t.Fatalf("video request = %v", video.Request)
	}
	var form map[string]string
	if err := json.Unmarshal(video.Request["form"], &form); err != nil || !reflect.DeepEqual(form, map[string]string{"model": "<served-model>", "prompt": "A sunrise over mountains"}) {
		t.Fatalf("video form = %s, %v", video.Request["form"], err)
	}
	var followUps []string
	for _, followUp := range video.FollowUps {
		if got, want := wireKeys(followUp), []string{"endpoint", "method"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("follow-up keys = %v, want %v", got, want)
		}
		followUps = append(followUps, string(followUp["method"])+" "+string(followUp["endpoint"]))
	}
	if want := []string{`"GET" "/v1/videos/{id}"`, `"GET" "/v1/videos/{id}/content"`, `"DELETE" "/v1/videos/{id}"`}; !reflect.DeepEqual(followUps, want) {
		t.Fatalf("video follow-ups = %v, want %v", followUps, want)
	}
	if !strings.Contains(video.Curl, `--form-string prompt='A sunrise over mountains'`) ||
		!strings.Contains(video.Python, `"prompt": (None, "A sunrise over mountains"),`) ||
		!strings.Contains(video.Python, `requests.post(base_url + "/v1/videos", headers=headers, files=form)`) {
		t.Fatalf("video snippets:\n%s\n%s", video.Curl, video.Python)
	}
}

// The Playground builds its example from the operations stored on the model:
// one that declares the requirement gets the multimodal message, one that
// declares its example content gets those parts as written, and one stored
// before either field existed keeps the text-only message.
func TestPlaygroundCatalogExampleFollowsTheStoredInlineImageRequirement(t *testing.T) {
	st, err := store.Open("file:playground_inline_image_test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	node, _ := st.RegisterNode("inline-image-node", store.HashToken("token"), "inline-image-node")
	for index, item := range []struct{ served, operations string }{
		{"vision-required", `[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream","request_encoding":"json","inputs":[],"requires_inline_image":true}]`},
		{"vision-optional", `[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream","request_encoding":"json","inputs":[]}]`},
		{"content-parts", `[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream","request_encoding":"json","inputs":[],"example_content":[{"type":"text","source_lang_code":"en","target_lang_code":"zh","text":"Hello"}]}]`},
	} {
		model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "acme/" + item.served, Revision: "main", Name: item.served, Operations: item.operations, InputModalities: `["text","image"]`})
		if err != nil {
			t.Fatal(err)
		}
		dep, err := createDeployment(st, &store.Deployment{ModelID: model.ID, NodeID: node.ID, ServedName: item.served, State: "active", Engine: "callable"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateInstance(&store.Instance{UUID: item.served, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 30100 + index}); err != nil {
			t.Fatal(err)
		}
	}
	signer, _ := auth.NewTokenSigner("inline-image-secret", time.Hour)
	token, _ := managementSessionTestToken(t, st, signer, auth.Claims{UserID: 1, Username: "admin", Role: "admin"})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/playground/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	Router(Deps{Store: st, AuthSigner: signer}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var wire struct {
		Models []struct {
			ID         string `json:"id"`
			Operations []struct {
				Type    string      `json:"type"`
				Example wireExample `json:"example"`
			} `json:"operations"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, model := range wire.Models {
		if len(model.Operations) != 1 || model.Operations[0].Type != "openai.chat" {
			t.Fatalf("%s operations = %+v", model.ID, model.Operations)
		}
		content := wireChatContent(t, model.Operations[0].Example, model.ID)
		switch model.ID {
		case "vision-required":
			wantInlineImageContent(t, content)
		case "vision-optional":
			if string(content) != `"Hello"` {
				t.Fatalf("an operation stored without the requirement sends %s", content)
			}
		case "content-parts":
			if string(content) != translationExampleContent {
				t.Fatalf("an operation stored with its example content sends %s, want %s", content, translationExampleContent)
			}
		default:
			t.Fatalf("unexpected model %q", model.ID)
		}
		seen[model.ID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("models on the wire = %v", seen)
	}
}
