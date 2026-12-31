package inferenceapi

import (
	"strings"
	"testing"
)

// pythonPayload is the JSON a Python snippet decodes into payload.
func pythonPayload(t *testing.T, python string) string {
	t.Helper()
	_, after, found := strings.Cut(python, "\npayload = json.loads(r'''\n")
	payload, _, sent := strings.Cut(after, "\n''')\nresponse = ")
	if !strings.Contains(python, "import json\n") || !found || !sent {
		t.Fatalf("the snippet assigns no payload it then sends:\n%s", python)
	}
	return payload
}

// The JSON shown in the Python snippet has the same constants, strings and
// key order as the structured request and the curl snippet.
func TestPythonSnippetKeepsJSONConstants(t *testing.T) {
	for _, tc := range []struct{ mode, python, json string }{
		{"stream", `"stream": true`, `"stream":true`},
		{"sync", `"stream": false`, `"stream":false`},
	} {
		example, err := BuildExample(Operation{Type: OperationChat, Mode: tc.mode}, "svc")
		if err != nil {
			t.Fatal(err)
		}
		want := "{\n    \"messages\": [\n        {\n            \"content\": \"Hello\",\n            \"role\": \"user\"\n        }\n    ],\n    \"model\": \"svc\",\n    " + tc.python + "\n}"
		if got := pythonPayload(t, example.Python); got != want {
			t.Errorf("%s chat payload:\n%s\nwant:\n%s", tc.mode, got, want)
		}
		if !strings.Contains(string(example.Request.Body), tc.json) || !strings.Contains(example.Curl, tc.json) {
			t.Errorf("%s chat request and curl do not keep the JSON spelling:\n%s\n%s", tc.mode, example.Request.Body, example.Curl)
		}
	}

	// Every constant, at any depth, and the same words inside strings, which
	// stay as written.
	example, err := BuildExample(Operation{
		Type: OperationCompletions, Mode: "sync",
		RequestDefaults: map[string]any{
			"echo":       false,
			"logprobs":   nil,
			"extra_body": map[string]any{"skip_special_tokens": true},
			"stop":       []any{"true", "null"},
		},
		ExampleInput: map[string]string{"prompt": `Is it true or null? Answer "false".`},
	}, "svc")
	if err != nil {
		t.Fatal(err)
	}
	want := `{
    "echo": false,
    "extra_body": {
        "skip_special_tokens": true
    },
    "logprobs": null,
    "max_tokens": 256,
    "model": "svc",
    "prompt": "Is it true or null? Answer \"false\".",
    "stop": [
        "true",
        "null"
    ],
    "stream": false
}`
	if got := pythonPayload(t, example.Python); got != want {
		t.Errorf("completion payload:\n%s\nwant:\n%s", got, want)
	}
	if got, want := string(example.Request.Body), `{"echo":false,"extra_body":{"skip_special_tokens":true},"logprobs":null,"max_tokens":256,"model":"svc","prompt":"Is it true or null? Answer \"false\".","stop":["true","null"],"stream":false}`; got != want {
		t.Errorf("completion body = %s, want %s", got, want)
	}
	if !strings.Contains(example.Curl, "--data '"+string(example.Request.Body)+"'") {
		t.Errorf("completion curl does not send the JSON body:\n%s", example.Curl)
	}
}
