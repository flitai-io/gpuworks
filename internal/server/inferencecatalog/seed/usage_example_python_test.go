package seed

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
)

// The Python snippet of a usage example is run here as a user would run it,
// against a local server that records what arrives. What arrives must be the
// structured request the same example states: a snippet that does not run, or
// that sends something else, is a wrong example however its text reads.

// servedExampleModel stands for a deployment's served name. The snippets run
// with a name because the catalog placeholder is not one: a user replaces it
// before running anything.
const servedExampleModel = "served-name"

// sentRequest is one request a snippet made, as the server read it.
type sentRequest struct {
	Method      string
	Path        string
	Model       string            // the model query parameter
	ContentType string            // the media type, without its parameters
	JSON        any               // the body of an application/json request
	Form        map[string]string // the parts of a multipart/form-data request; an upload reads "@" + its file name
	Uploads     map[string]string // the bytes of each uploaded part
}

// exampleEndpoint records the requests of each snippet under the API key the
// snippet ran with, and answers enough for a snippet to finish: a job to a
// POST or a status GET, bytes to a content GET. It is not an engine: what it
// checks is what a client put on the wire.
type exampleEndpoint struct {
	mu   sync.Mutex
	sent map[string][]sentRequest
}

func (e *exampleEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request := sentRequest{Method: r.Method, Path: r.URL.Path, Model: r.URL.Query().Get("model")}
	mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	request.ContentType = mediaType
	switch mediaType {
	case "application/json":
		if err := json.NewDecoder(r.Body).Decode(&request.JSON); err != nil {
			http.Error(w, "body is not JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
	case "multipart/form-data":
		request.Form, request.Uploads = map[string]string{}, map[string]string{}
		reader := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				http.Error(w, "body is not a multipart form: "+err.Error(), http.StatusBadRequest)
				return
			}
			value, err := io.ReadAll(part)
			if err != nil {
				http.Error(w, "body is not a multipart form: "+err.Error(), http.StatusBadRequest)
				return
			}
			if part.FileName() == "" {
				request.Form[part.FormName()] = string(value)
				continue
			}
			request.Form[part.FormName()] = "@" + part.FileName()
			request.Uploads[part.FormName()] = string(value)
		}
	}
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	e.mu.Lock()
	e.sent[key] = append(e.sent[key], request)
	e.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/content") {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, "mp4")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"id":"job-1","status":"completed"}`)
}

func (e *exampleEndpoint) requests(key string) []sentRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sent[key]
}

// runnableExample is one distinct usage example of the built-in catalog,
// named after the first spec that shows it.
type runnableExample struct {
	name       string
	example    inferenceapi.Example
	audioFiles map[string]string
}

func operationAudioFiles(operation inferenceapi.Operation) map[string]string {
	var files map[string]string
	for _, field := range operation.Inputs {
		if field.Kind != "audio" || field.Encoding != "data_url" {
			continue
		}
		filename, ok := strings.CutPrefix(operation.ExampleInput[field.Name], "@")
		if !ok || filename == "" || !strings.HasSuffix(strings.ToLower(filename), ".wav") {
			continue
		}
		if files == nil {
			files = map[string]string{}
		}
		files[field.Name] = filename
	}
	return files
}

// builtinExamples are the distinct HTTP usage examples of the built-in specs,
// generated for a served model. A realtime example opens a WebSocket and is
// not among them.
func builtinExamples(t *testing.T) []runnableExample {
	t.Helper()
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	var examples []runnableExample
	seen := map[string]bool{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if spec.API == nil {
				continue
			}
			contract, err := inferenceapi.NormalizeContract(*spec.API)
			if err != nil {
				t.Fatalf("%s/%s: %v", model.ModelID, spec.Name, err)
			}
			for _, operation := range contract.Operations {
				example, err := inferenceapi.BuildExample(operation, servedExampleModel)
				if err != nil {
					t.Fatalf("%s/%s %s: %v", model.ModelID, spec.Name, operation.Type, err)
				}
				if example.Request.ContentType == "" {
					continue
				}
				// Distinct by the request as well as the snippet: two
				// examples that share a snippet but not a request cannot
				// both be right.
				identity, err := json.Marshal([]any{example.Request, example.FollowUps, example.Python})
				if err != nil {
					t.Fatal(err)
				}
				if seen[string(identity)] {
					continue
				}
				seen[string(identity)] = true
				examples = append(examples, runnableExample{
					name:       model.ModelID + "/" + spec.Name + " " + operation.Type,
					example:    example,
					audioFiles: operationAudioFiles(operation),
				})
			}
		}
	}
	return examples
}

// uploadContent is what the file a form names as "@path" holds here.
func uploadContent(path string) string { return "upload " + path }

// wantFirstRequest is the structured request of an example, as a server
// reads it.
func wantFirstRequest(t *testing.T, item runnableExample) sentRequest {
	t.Helper()
	request := item.example.Request
	want := sentRequest{Method: request.Method, Path: request.Endpoint, ContentType: request.ContentType}
	if len(request.Body) > 0 {
		if err := json.Unmarshal(request.Body, &want.JSON); err != nil {
			t.Fatalf("%s: %v", item.name, err)
		}
		if len(item.audioFiles) > 0 {
			if body, ok := want.JSON.(map[string]any); ok {
				for field, filename := range item.audioFiles {
					body[field] = "data:audio/wav;base64," + base64.StdEncoding.EncodeToString([]byte(uploadContent(filename)))
				}
			}
		}
	}
	if request.Form != nil {
		want.Form, want.Uploads = map[string]string{}, map[string]string{}
		for key, value := range request.Form {
			want.Form[key] = value
			if path, upload := strings.CutPrefix(value, "@"); upload {
				want.Uploads[key] = uploadContent(path)
			}
		}
	}
	return want
}

// pythonSnippetRunner runs each snippet in turn, in its own directory and
// with its own API key, and prints the error of each one that raised.
const pythonSnippetRunner = `
import contextlib, io, json, os, sys

root = os.getcwd()
with open(sys.argv[1], encoding="utf-8") as snippets:
    failed = {}
    for key, source in json.load(snippets).items():
        os.chdir(os.path.join(root, key))
        os.environ["GPUWORKS_API_KEY"] = key
        try:
            with contextlib.redirect_stdout(io.StringIO()):
                exec(compile(source, key, "exec"), {"__name__": "__main__"})
        except (Exception, SystemExit) as exc:
            failed[key] = f"{type(exc).__name__}: {exc}"
print(json.dumps(failed))
`

// Every Python snippet of the built-in catalog runs to its end and sends the
// request its example states: the same JSON body, or the same multipart form
// with its uploads, and for a job the status and content requests after it.
// The snippets run with the real requests library, so what is compared is
// what that library puts on the wire for the snippet's arguments.
//
//	go test -count=1 -v -run '^TestBuiltinPythonExamplesSendTheRequestTheyState$' ./internal/server/inferencecatalog/seed
func TestBuiltinPythonExamplesSendTheRequestTheyState(t *testing.T) {
	python := pythonWith(t, "requests", "the Python usage examples were not run")
	examples := builtinExamples(t)
	runPythonExamples(t, python, examples, true)
}

// A JSON openai.audio.speech example that declares a local WAV reference file
// must encode that file into a data URL before posting JSON.
func TestAudioSpeechJSONPythonExampleEncodesWAVFixtures(t *testing.T) {
	python := pythonWith(t, "requests", "the Python usage examples were not run")
	op := inferenceapi.Operation{
		Type:     inferenceapi.OperationAudioSpeech,
		Endpoint: "/v1/audio/speech",
		Mode:     "sync",
		Inputs: []inferenceapi.InputField{
			{Name: "voice", Kind: "select", Options: []string{"casual_female"}},
			{Name: "ref_audio", Kind: "audio", Encoding: "data_url"},
		},
		ExampleInput: map[string]string{"voice": "casual_female", "ref_audio": "@reference.wav"},
	}
	example, err := inferenceapi.BuildExample(op, servedExampleModel)
	if err != nil {
		t.Fatal(err)
	}
	runPythonExamples(t, python, []runnableExample{{
		name:       "synthetic/speech-ref-audio openai.audio.speech",
		example:    example,
		audioFiles: operationAudioFiles(op),
	}}, false)
}

func runPythonExamples(t *testing.T, python string, examples []runnableExample, requireBothTypes bool) {
	t.Helper()
	endpoint := &exampleEndpoint{sent: map[string][]sentRequest{}}
	server := httptest.NewServer(endpoint)
	defer server.Close()

	// Each snippet gets its own input fixtures and output files.
	dir := t.TempDir()
	snippets := map[string]string{}
	types := map[string]int{}
	for index, item := range examples {
		key := fmt.Sprintf("example-%d", index)
		snippetDir := filepath.Join(dir, key)
		if err := os.Mkdir(snippetDir, 0o700); err != nil {
			t.Fatal(err)
		}
		snippets[key] = item.example.Python
		types[item.example.Request.ContentType]++
		for _, value := range item.example.Request.Form {
			if path, upload := strings.CutPrefix(value, "@"); upload {
				if err := os.WriteFile(filepath.Join(snippetDir, path), []byte(uploadContent(path)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, filename := range item.audioFiles {
			if err := os.WriteFile(filepath.Join(snippetDir, filename), []byte(uploadContent(filename)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// One of each kind at least, or the comparison below proves nothing.
	if requireBothTypes && (types["application/json"] == 0 || types["multipart/form-data"] == 0) {
		t.Fatalf("the built-in catalog shows no JSON or no multipart example: %v", types)
	}
	encoded, err := json.Marshal(snippets)
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(t.TempDir(), "snippets.json")
	if err := os.WriteFile(list, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, python, "-B", "-c", pythonSnippetRunner, list)
	command.Dir = dir
	// No proxy, which would take a request for the local server elsewhere, no
	// netrc, whose credentials requests prefers to the snippet's header, and
	// none of the caller's own GPUWORKS_ settings.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasSuffix(strings.ToLower(name), "_proxy") && !strings.HasPrefix(name, "GPUWORKS_") && name != "NETRC" {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, "GPUWORKS_URL="+server.URL, "NETRC="+filepath.Join(dir, "no-netrc"))
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("snippet runner: %v\n%s", err, stderr.String())
	}
	failed := map[string]string{}
	if err := json.Unmarshal(output, &failed); err != nil {
		t.Fatalf("snippet runner output %q: %v", output, err)
	}

	for index, item := range examples {
		key := fmt.Sprintf("example-%d", index)
		if reason := failed[key]; reason != "" {
			t.Errorf("%s: the Python snippet raised %s\n%s", item.name, reason, item.example.Python)
			continue
		}
		want := []sentRequest{wantFirstRequest(t, item)}
		if len(item.example.FollowUps) > 0 {
			// The snippet reads the job back: its status, then its content.
			for _, followUp := range item.example.FollowUps[:2] {
				want = append(want, sentRequest{Method: followUp.Method, Path: strings.ReplaceAll(followUp.Endpoint, "{id}", "job-1"), Model: servedExampleModel})
			}
		}
		if got := endpoint.requests(key); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the Python snippet sent\n%+v\nwant\n%+v\n%s", item.name, got, want, item.example.Python)
		}
	}
	t.Logf("ran %d distinct Python snippets: %v", len(examples), types)
}
