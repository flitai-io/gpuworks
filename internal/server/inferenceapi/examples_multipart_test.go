package inferenceapi

import (
	"reflect"
	"strings"
	"testing"
)

// The Python snippet of a multipart operation sends the same form as the
// structured request and the curl snippet: every text field and every file
// upload, as multipart/form-data. It used to be the audio transcription
// snippet whatever the operation was, so a video or an image edit uploaded
// audio.wav as "file" and sent no prompt.
func TestMultipartExampleSendsItsFormFromCurlAndPython(t *testing.T) {
	const comment = "# files= makes requests send multipart/form-data; (None, value) is a plain form field.\n"
	for _, tc := range []struct {
		name      string
		operation Operation
		form      map[string]string
		curl      string
		python    string
	}{
		{
			name:      "video with a prompt only",
			operation: Operation{Type: OperationVideoGenerate, RequestEncoding: EncodingMultipart},
			form:      map[string]string{"model": "svc", "prompt": "A sunrise over mountains"},
			curl: `curl -X POST "$GPUWORKS_URL/v1/videos" \
  -H "Authorization: Bearer $GPUWORKS_API_KEY" \
  --form-string model=svc \
  --form-string prompt='A sunrise over mountains'

`,
			python: comment + `form = {
    "model": (None, "svc"),
    "prompt": (None, "A sunrise over mountains"),
}
response = requests.post(base_url + "/v1/videos", headers=headers, files=form)
response.raise_for_status()
job = response.json()
`,
		},
		{
			name: "video with declared inputs",
			operation: Operation{Type: OperationVideoGenerate, Endpoint: "/v1/videos/sync", Mode: "sync", RequestEncoding: EncodingMultipart, Inputs: []InputField{
				{Name: "size", Kind: "select", Options: []string{"832x480", "640x360"}, Default: "832x480"},
				{Name: "seconds", Kind: "number", Default: 4},
				{Name: "negative_prompt", Kind: "text", Default: "@keep-as-text"},
				{Name: "fps", Kind: "number"},
			}},
			form: map[string]string{"model": "svc", "negative_prompt": "@keep-as-text", "prompt": "A sunrise over mountains", "seconds": "4", "size": "832x480"},
			curl: `curl -X POST "$GPUWORKS_URL/v1/videos/sync" \
  -H "Authorization: Bearer $GPUWORKS_API_KEY" \
  --form-string model=svc \
  --form-string negative_prompt='@keep-as-text' \
  --form-string prompt='A sunrise over mountains' \
  --form-string seconds=4 \
  --form-string size=832x480`,
			python: comment + `form = {
    "model": (None, "svc"),
    "negative_prompt": (None, "@keep-as-text"),
    "prompt": (None, "A sunrise over mountains"),
    "seconds": (None, "4"),
    "size": (None, "832x480"),
}
response = requests.post(base_url + "/v1/videos/sync", headers=headers, files=form)
response.raise_for_status()
`,
		},
		{
			name:      "image edit",
			operation: Operation{Type: OperationImageEdit},
			form:      map[string]string{"image": "@input.png", "model": "svc", "prompt": "Make the background blue"},
			curl: `curl -X POST "$GPUWORKS_URL/v1/images/edits" \
  -H "Authorization: Bearer $GPUWORKS_API_KEY" \
  -F image='@input.png' \
  --form-string model=svc \
  --form-string prompt='Make the background blue'`,
			python: comment + `with open("input.png", "rb") as upload:
    form = {
        "image": upload,
        "model": (None, "svc"),
        "prompt": (None, "Make the background blue"),
    }
    response = requests.post(base_url + "/v1/images/edits", headers=headers, files=form)
response.raise_for_status()
print(response.json())`,
		},
		{
			name:      "audio transcription",
			operation: Operation{Type: OperationAudioTranscribe},
			form:      map[string]string{"file": "@audio.wav", "model": "svc"},
			curl: `curl -X POST "$GPUWORKS_URL/v1/audio/transcriptions" \
  -H "Authorization: Bearer $GPUWORKS_API_KEY" \
  -F file='@audio.wav' \
  --form-string model=svc`,
			python: comment + `with open("audio.wav", "rb") as upload:
    form = {
        "file": upload,
        "model": (None, "svc"),
    }
    response = requests.post(base_url + "/v1/audio/transcriptions", headers=headers, files=form)
response.raise_for_status()
print(response.json())`,
		},
		{
			name: "two uploads",
			operation: Operation{Type: OperationVideoGenerate, RequestEncoding: EncodingMultipart, Inputs: []InputField{
				{Name: "first_frame", Kind: "file", Encoding: "multipart", Required: true},
				{Name: "last_frame", Kind: "file", Encoding: "multipart", Required: true},
			}},
			form: map[string]string{"first_frame": "@fixture.bin", "last_frame": "@fixture.bin", "model": "svc", "prompt": "A sunrise over mountains"},
			curl: `  -F first_frame='@fixture.bin' \
  -F last_frame='@fixture.bin' \
  --form-string model=svc \
  --form-string prompt='A sunrise over mountains'`,
			python: comment + `with open("fixture.bin", "rb") as upload_1, open("fixture.bin", "rb") as upload_2:
    form = {
        "first_frame": upload_1,
        "last_frame": upload_2,
        "model": (None, "svc"),
        "prompt": (None, "A sunrise over mountains"),
    }
    response = requests.post(base_url + "/v1/videos", headers=headers, files=form)
response.raise_for_status()
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			example, err := BuildExample(tc.operation, "svc")
			if err != nil {
				t.Fatal(err)
			}
			if example.Request.Method != "POST" || example.Request.ContentType != "multipart/form-data" || len(example.Request.Body) != 0 {
				t.Fatalf("request = %+v", example.Request)
			}
			if !reflect.DeepEqual(example.Request.Form, tc.form) {
				t.Fatalf("form = %v, want %v", example.Request.Form, tc.form)
			}
			if !strings.Contains(example.Curl, tc.curl) {
				t.Errorf("curl:\n%s\nwant it to contain:\n%s", example.Curl, tc.curl)
			}
			if !strings.Contains(example.Python, tc.python) {
				t.Errorf("python:\n%s\nwant it to contain:\n%s", example.Python, tc.python)
			}
			// requests sends a dict given as data= alone as a urlencoded
			// form and json= as JSON; neither is multipart.
			for _, other := range []string{"data=", "json="} {
				if strings.Contains(example.Python, other) {
					t.Errorf("python sends %s, which is not multipart:\n%s", other, example.Python)
				}
			}
			uploads := strings.Count(tc.curl, "  -F ")
			if got := strings.Count(example.Python, `, "rb") as `); got != uploads {
				t.Errorf("python opens %d files to upload, the form has %d:\n%s", got, uploads, example.Python)
			}
			if _, transcription := tc.form["file"]; !transcription && strings.Contains(example.Python, "audio.wav") {
				t.Errorf("python uploads audio.wav to %s:\n%s", example.Request.Endpoint, example.Python)
			}
		})
	}
}
