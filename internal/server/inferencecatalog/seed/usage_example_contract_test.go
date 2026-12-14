package seed

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

// The usage example a template shows is a request its own service answers.
// These tests build the example of a built-in spec the way the template page
// does and hold it to the contract of the engine or adapter the spec launches.

const (
	exampleModel        = "<served-model>"
	wan21ModelID        = "wan-ai/wan2.1-t2v-1.3b-diffusers"
	visionRemoteAdapter = "vision_remote_adapter"
)

// specOperation is the normalized operation of one type a spec declares.
func specOperation(t *testing.T, modelID string, spec inferencecatalog.InferenceSpec, operationType string) inferenceapi.Operation {
	t.Helper()
	if spec.API == nil {
		t.Fatalf("%s/%s declares no api", modelID, spec.Name)
	}
	contract, err := inferenceapi.NormalizeContract(*spec.API)
	if err != nil {
		t.Fatalf("%s/%s: %v", modelID, spec.Name, err)
	}
	for _, operation := range contract.Operations {
		if operation.Type == operationType {
			return operation
		}
	}
	t.Fatalf("%s/%s declares no %s operation", modelID, spec.Name, operationType)
	return inferenceapi.Operation{}
}

// SGLang's POST /v1/videos reads the prompt from a multipart form: it answers
// "prompt is required" to a form without one, and parses any body that is not
// multipart/form-data as JSON ("Invalid request body: ... prompt Field
// required" when that finds none). The Wan2.1 specs declare the multipart
// encoding, so all three renderings of the example must send the prompt as a
// form field.
func TestWan21VideoExampleSendsThePromptAsMultipart(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	specs := 0
	for _, model := range catalog.Models {
		if model.ModelID != wan21ModelID {
			continue
		}
		for _, spec := range model.Specs {
			specs++
			operation := specOperation(t, model.ModelID, spec, inferenceapi.OperationVideoGenerate)
			if operation.Endpoint != "/v1/videos" || operation.Mode != "async" || operation.RequestEncoding != inferenceapi.EncodingMultipart {
				t.Fatalf("%s operation = %+v", spec.Name, operation)
			}
			example, err := inferenceapi.BuildExample(operation, exampleModel)
			if err != nil {
				t.Fatalf("%s: %v", spec.Name, err)
			}
			request := example.Request
			if request.Method != "POST" || request.Endpoint != "/v1/videos" || request.ContentType != "multipart/form-data" || len(request.Body) != 0 {
				t.Errorf("%s request = %+v", spec.Name, request)
			}
			// Every input these specs declare is optional and has no default,
			// so the example is the model and the prompt alone.
			if want := map[string]string{"model": exampleModel, "prompt": "A sunrise over mountains"}; !reflect.DeepEqual(request.Form, want) {
				t.Errorf("%s form = %v, want %v", spec.Name, request.Form, want)
			}
			if want := "curl -X POST \"$GPUWORKS_URL/v1/videos\" \\\n  -H \"Authorization: Bearer $GPUWORKS_API_KEY\" \\\n  --form-string model='<served-model>' \\\n  --form-string prompt='A sunrise over mountains'\n"; !strings.HasPrefix(example.Curl, want) {
				t.Errorf("%s curl:\n%s", spec.Name, example.Curl)
			}
			if want := "form = {\n    \"model\": (None, \"<served-model>\"),\n    \"prompt\": (None, \"A sunrise over mountains\"),\n}\nresponse = requests.post(base_url + \"/v1/videos\", headers=headers, files=form)\n"; !strings.Contains(example.Python, want) {
				t.Errorf("%s python:\n%s", spec.Name, example.Python)
			}
			if strings.Contains(example.Python, "audio.wav") || strings.Contains(example.Python, "data=") {
				t.Errorf("%s python is not a multipart video request:\n%s", spec.Name, example.Python)
			}
			// The job is read back from the same route.
			var followUps []string
			for _, followUp := range example.FollowUps {
				followUps = append(followUps, followUp.Method+" "+followUp.Endpoint)
			}
			if want := []string{"GET /v1/videos/{id}", "GET /v1/videos/{id}/content", "DELETE /v1/videos/{id}"}; !reflect.DeepEqual(followUps, want) {
				t.Errorf("%s follow-ups = %v, want %v", spec.Name, followUps, want)
			}
		}
	}
	if specs != 3 {
		t.Fatalf("checked %d Wan2.1 specs, want 3", specs)
	}
}

// adapterModule is the module a callable spec passes as --adapter
// (module[:factory]), or "".
func adapterModule(args []string) string {
	for index := 0; index+1 < len(args); index++ {
		if args[index] == "--adapter" {
			module, _, _ := strings.Cut(args[index+1], ":")
			return module
		}
	}
	return ""
}

type visionRemoteSpec struct {
	name string // model_id/spec
	spec inferencecatalog.InferenceSpec
	chat inferenceapi.Operation
}

// visionRemoteSpecs are the built-in specs served by vision_remote_adapter.
func visionRemoteSpecs(t *testing.T) []visionRemoteSpec {
	t.Helper()
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	var found []visionRemoteSpec
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if adapterModule(spec.Args) != visionRemoteAdapter {
				continue
			}
			found = append(found, visionRemoteSpec{
				name: model.ModelID + "/" + spec.Name, spec: spec,
				chat: specOperation(t, model.ModelID, spec, inferenceapi.OperationChat),
			})
		}
	}
	names := map[string]bool{}
	for _, item := range found {
		names[item.name] = true
	}
	for _, want := range []string{
		"ath-maas/ovis2.5-2b/bf16-callable-hygon-5b05949a",
		"ath-maas/ovis2.5-9b/bf16-callable-hygon-b39912db",
		"zai-org/glm-4.1v-9b-base/bf16-callable-hygon-ffbf0c54",
	} {
		if !names[want] {
			t.Fatalf("%s is not served by %s any more; specs found: %v", want, visionRemoteAdapter, names)
		}
	}
	return found
}

// chatExampleContent is the content of the example's one user message.
func chatExampleContent(t *testing.T, name string, example inferenceapi.Example) json.RawMessage {
	t.Helper()
	var body struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(example.Request.Body, &body); err != nil || len(body.Messages) != 1 || body.Messages[0].Role != "user" {
		t.Fatalf("%s example body = %s, %v", name, example.Request.Body, err)
	}
	return body.Messages[0].Content
}

// vision_remote_adapter refuses a chat message without one inline image_url
// ("vision request requires one inline image_url"), so every spec it serves
// declares that, and its example sends a text part and an inline PNG. The
// vLLM tier of the same model takes text alone and keeps the plain example.
func TestVisionRemoteAdapterSpecsDeclareTheInlineImageTheyRequire(t *testing.T) {
	for _, item := range visionRemoteSpecs(t) {
		if !item.chat.RequiresInlineImage {
			t.Errorf("%s is served by %s but its chat operation does not declare requires_inline_image", item.name, visionRemoteAdapter)
			continue
		}
		example, err := inferenceapi.BuildExample(item.chat, exampleModel)
		if err != nil {
			t.Fatalf("%s: %v", item.name, err)
		}
		var parts []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		content := chatExampleContent(t, item.name, example)
		if err := json.Unmarshal(content, &parts); err != nil || len(parts) != 2 ||
			parts[0].Type != "text" || strings.TrimSpace(parts[0].Text) == "" ||
			parts[1].Type != "image_url" || !strings.HasPrefix(parts[1].ImageURL.URL, "data:image/png;base64,") {
			t.Errorf("%s example content = %s, %v", item.name, content, err)
		}
	}

	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	checked := false
	for _, model := range catalog.Models {
		if model.ModelID != "ath-maas/ovis2.5-9b" {
			continue
		}
		for _, spec := range model.Specs {
			if spec.Name != "bf16-vllm-ppu-d73b2283" {
				continue
			}
			checked = true
			chat := specOperation(t, model.ModelID, spec, inferenceapi.OperationChat)
			example, err := inferenceapi.BuildExample(chat, exampleModel)
			if err != nil {
				t.Fatal(err)
			}
			if chat.RequiresInlineImage || string(chatExampleContent(t, spec.Name, example)) != `"Hello"` {
				t.Errorf("the vLLM tier requires an inline image: %+v\n%s", chat, example.Request.Body)
			}
		}
	}
	if !checked {
		t.Fatal("ath-maas/ovis2.5-9b has no bf16-vllm-ppu-d73b2283 spec")
	}
}

// pythonWith is a python3 that can import module, for a test that runs
// Python. Where there is none the test is skipped, naming what it left
// unchecked (lost), or fails under GPUWORKS_TEST_STRICT=1, where a skip must
// not read as a pass.
func pythonWith(t *testing.T, module, lost string) string {
	t.Helper()
	unavailable := func(reason string) {
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatal(reason)
		}
		t.Skip(reason + ": " + lost)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		unavailable("python3 not available")
	}
	if output, err := exec.Command(python, "-B", "-c", "import "+module).CombinedOutput(); err != nil {
		unavailable("python3 cannot import " + module + " (" + strings.TrimSpace(lastLine(string(output))) + ")")
	}
	return python
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return lines[len(lines)-1]
}

// shippedAdapter writes the adapter module a spec ships (a member of one of
// its asset archives, as embedded in the server) to a file and returns its
// path.
func shippedAdapter(t *testing.T, item visionRemoteSpec) string {
	t.Helper()
	modelID, _, _ := strings.Cut(item.name, "/"+item.spec.Name)
	member := visionRemoteAdapter + ".py"
	for _, asset := range item.spec.Assets {
		archive, err := embeddedCatalog.ReadFile("catalog/models/" + modelID + "/" + asset.File)
		if err != nil {
			t.Fatalf("%s asset %s: %v", item.name, asset.File, err)
		}
		unzipped, err := gzip.NewReader(bytes.NewReader(archive))
		if err != nil {
			continue // not an archive this adapter could be in
		}
		reader := tar.NewReader(unzipped)
		for {
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("%s asset %s: %v", item.name, asset.File, err)
			}
			if header.Name != member {
				continue
			}
			source, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("%s asset %s: %v", item.name, asset.File, err)
			}
			path := filepath.Join(t.TempDir(), member)
			if err := os.WriteFile(path, source, 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}
	}
	t.Fatalf("%s ships no %s in its assets", item.name, member)
	return ""
}

// visionAdapterHarness runs the adapter's own request parsing on a chat
// request body and prints what it made of it, or the error it raised.
const visionAdapterHarness = `
import importlib.util, json, sys

spec = importlib.util.spec_from_file_location("vision_remote_adapter", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
with open(sys.argv[2], encoding="utf-8") as body:
    messages = json.load(body)["messages"]
try:
    prompt, image = module.request_input(messages)
except Exception as exc:
    print(json.dumps({"error": f"{type(exc).__name__}: {exc}"}))
else:
    print(json.dumps({"prompt": prompt, "mode": image.mode, "size": list(image.size)}))
`

type adapterVerdict struct {
	Error  string `json:"error"`
	Prompt string `json:"prompt"`
	Mode   string `json:"mode"`
	Size   []int  `json:"size"`
}

func runVisionAdapter(t *testing.T, python, adapter string, body []byte) adapterVerdict {
	t.Helper()
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(python, "-B", "-c", visionAdapterHarness, adapter, path)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("adapter harness: %v\n%s", err, stderr.String())
	}
	var verdict adapterVerdict
	if err := json.Unmarshal(output, &verdict); err != nil {
		t.Fatalf("adapter harness output %q: %v", output, err)
	}
	return verdict
}

// The example body of a vision_remote_adapter spec goes through the request
// parsing of the adapter that spec ships, with a real image decoder: it
// yields the prompt and a 32x32 RGB picture. The text-only example the same
// operation had before it declared the requirement is refused with the error
// a deployment answered.
//
//	go test -count=1 -v -run '^TestShippedVisionAdapterTakesTheChatExampleOfItsSpecs$' ./internal/server/inferencecatalog/seed
func TestShippedVisionAdapterTakesTheChatExampleOfItsSpecs(t *testing.T) {
	// Pillow decodes the picture, as it does in the adapter's container.
	python := pythonWith(t, "PIL.Image", "the shipped vision adapter did not parse the chat example")
	for _, item := range visionRemoteSpecs(t) {
		adapter := shippedAdapter(t, item)
		example, err := inferenceapi.BuildExample(item.chat, exampleModel)
		if err != nil {
			t.Fatalf("%s: %v", item.name, err)
		}
		got := runVisionAdapter(t, python, adapter, example.Request.Body)
		if want := (adapterVerdict{Prompt: "Describe this image.", Mode: "RGB", Size: []int{32, 32}}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the shipped adapter made %+v of the example, want %+v\n%s", item.name, got, want, example.Request.Body)
		}

		textOnly := item.chat
		textOnly.RequiresInlineImage = false
		plain, err := inferenceapi.BuildExample(textOnly, exampleModel)
		if err != nil {
			t.Fatalf("%s: %v", item.name, err)
		}
		if got := runVisionAdapter(t, python, adapter, plain.Request.Body); got.Error != "ValueError: vision request requires one inline image_url" {
			t.Errorf("%s: the shipped adapter made %+v of a text-only chat, want it refused", item.name, got)
		}
	}
}
