package inferenceapi

import (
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
	"testing"
)

var multipartExampleCases = []struct {
	name      string
	operation Operation
	form      map[string]string // an upload reads "@" + its file name
	python    string
}{
	{
		name:      "video with a prompt only",
		operation: Operation{Type: OperationVideoGenerate, RequestEncoding: EncodingMultipart},
		form:      map[string]string{"model": "svc", "prompt": "A sunrise over mountains"},
		python: `form = {
    "model": (None, "svc"),
    "prompt": (None, "A sunrise over mountains"),
}
response = requests.post(base_url + "/v1/videos", headers=headers, files=form)
response.raise_for_status()
`,
	},
	{
		name: "video with declared inputs",
		operation: Operation{Type: OperationVideoGenerate, Endpoint: "/v1/videos/sync", Mode: "sync", RequestEncoding: EncodingMultipart, Inputs: []InputField{
			{Name: "size", Kind: "select", Options: []string{"832x480", "640x360"}, Default: "832x480"},
			{Name: "seconds", Kind: "number", Default: 4},
			{Name: "negative_prompt", Kind: "text", Default: "@keep \"as\" text\n尾"},
			{Name: "fps", Kind: "number"},
		}},
		form: map[string]string{"model": "svc", "negative_prompt": "@keep \"as\" text\n尾", "prompt": "A sunrise over mountains", "seconds": "4", "size": "832x480"},
		python: `    "negative_prompt": (None, "@keep \"as\" text\n尾"),
    "prompt": (None, "A sunrise over mountains"),
    "seconds": (None, "4"),
    "size": (None, "832x480"),
}
`,
	},
	{
		name: "video with two uploads",
		operation: Operation{Type: OperationVideoGenerate, RequestEncoding: EncodingMultipart, Inputs: []InputField{
			{Name: "first_frame", Kind: "file", Encoding: "multipart", Required: true},
			{Name: "last_frame", Kind: "file", Encoding: "multipart", Required: true},
		}},
		form: map[string]string{"first_frame": "@fixture.bin", "last_frame": "@fixture.bin", "model": "svc", "prompt": "A sunrise over mountains"},
		python: `with open("fixture.bin", "rb") as upload_1, open("fixture.bin", "rb") as upload_2:
    form = {
        "first_frame": upload_1,
        "last_frame": upload_2,
`,
	},
	{
		name:      "image edit",
		operation: Operation{Type: OperationImageEdit},
		form:      map[string]string{"image": "@input.png", "model": "svc", "prompt": "Make the background blue"},
		python: `with open("input.png", "rb") as upload:
    form = {
        "image": upload,
        "model": (None, "svc"),
        "prompt": (None, "Make the background blue"),
    }
    response = requests.post(base_url + "/v1/images/edits", headers=headers, files=form)
`,
	},
	{
		name:      "audio transcription",
		operation: Operation{Type: OperationAudioTranscribe},
		form:      map[string]string{"file": "@audio.wav", "model": "svc"},
		python: `with open("audio.wav", "rb") as upload:
    form = {
        "file": upload,
        "model": (None, "svc"),
    }
    response = requests.post(base_url + "/v1/audio/transcriptions", headers=headers, files=form)
`,
	},
}

// The Python snippet of a multipart operation states the form of the
// structured request, not the audio transcription form for every operation.
func TestMultipartPythonExampleStatesItsForm(t *testing.T) {
	for _, tc := range multipartExampleCases {
		t.Run(tc.name, func(t *testing.T) {
			example, err := BuildExample(tc.operation, "svc")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(example.Request.Form, tc.form) {
				t.Fatalf("form = %v, want %v", example.Request.Form, tc.form)
			}
			if !strings.Contains(example.Python, tc.python) {
				t.Errorf("python:\n%s\nwant it to contain:\n%s", example.Python, tc.python)
			}
		})
	}
}

// Runs each snippet with the real requests package and reads the form off
// the wire: how requests encodes it is the behaviour a stub would hide.
func TestMultipartPythonExampleSendsItsForm(t *testing.T) {
	if out, err := exec.Command("python3", "-c", "import requests").CombinedOutput(); err != nil {
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatalf("python3 with requests is required: %v: %s", err, out)
		}
		t.Skipf("python3 with requests is not available: %v", err)
	}
	const fileBytes = "\x00\xffbytes"
	for _, tc := range multipartExampleCases {
		t.Run(tc.name, func(t *testing.T) {
			example, err := BuildExample(tc.operation, "svc")
			if err != nil {
				t.Fatal(err)
			}
			posts := make(chan map[string]string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					form, err := readMultipartForm(r, fileBytes)
					if err != nil || r.URL.Path != example.Request.Endpoint {
						http.Error(w, "not the expected multipart request", http.StatusBadRequest)
						t.Errorf("POST %s (%s): %v", r.URL.Path, r.Header.Get("Content-Type"), err)
						return
					}
					posts <- form
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"job-1","status":"completed"}`)
			}))
			defer server.Close()
			dir := t.TempDir()
			// The declared text that starts with "@" gets no file to upload.
			for _, value := range tc.form {
				if name, ok := strings.CutPrefix(value, "@"); ok && !strings.Contains(name, " ") {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(fileBytes), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			command := exec.Command("python3", "-c", example.Python)
			command.Dir = dir
			command.Env = append(os.Environ(), "GPUWORKS_URL="+server.URL, "GPUWORKS_API_KEY=test", "NO_PROXY=*")
			if out, err := command.CombinedOutput(); err != nil {
				t.Fatalf("run snippet: %v\n%s\n--- snippet\n%s", err, out, example.Python)
			}
			if len(posts) != 1 {
				t.Fatalf("snippet sent %d forms, want 1", len(posts))
			}
			if got := <-posts; !reflect.DeepEqual(got, tc.form) {
				t.Fatalf("sent form = %q, want %q", got, tc.form)
			}
		})
	}
}

// readMultipartForm reads the parts as the structured example writes them.
func readMultipartForm(r *http.Request, wantUpload string) (map[string]string, error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	form := map[string]string{}
	for reader := multipart.NewReader(r.Body, params["boundary"]); ; {
		part, err := reader.NextPart()
		if err == io.EOF {
			return form, nil
		}
		if err != nil {
			return nil, err
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return nil, err
		}
		text := string(value)
		if part.FileName() != "" && text == wantUpload {
			text = "@" + part.FileName()
		}
		form[part.FormName()] = text
	}
}
