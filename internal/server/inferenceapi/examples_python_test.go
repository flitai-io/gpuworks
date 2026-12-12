package inferenceapi

import (
	"strings"
	"testing"
)

// pythonPayload is the literal a Python snippet assigns to payload.
func pythonPayload(t *testing.T, python string) string {
	t.Helper()
	_, after, found := strings.Cut(python, "\npayload = ")
	payload, _, sent := strings.Cut(after, "\nresponse = ")
	if !found || !sent {
		t.Fatalf("the snippet assigns no payload it then sends:\n%s", python)
	}
	return payload
}

// The payload of a Python snippet is a Python literal, not the JSON text of
// the request: Python has no true, false or null, so a snippet that kept them
// stopped at "NameError: name 'true' is not defined" before it sent anything.
// Every chat and completion example states stream, so that was all of them.
// The structured request and the curl snippet keep the JSON spelling.
func TestPythonSnippetSpellsJSONConstantsAsPython(t *testing.T) {
	for _, tc := range []struct{ mode, python, json string }{
		{"stream", `"stream": True`, `"stream":true`},
		{"sync", `"stream": False`, `"stream":false`},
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
    "echo": False,
    "extra_body": {
        "skip_special_tokens": True
    },
    "logprobs": None,
    "max_tokens": 256,
    "model": "svc",
    "prompt": "Is it true or null? Answer \"false\".",
    "stop": [
        "true",
        "null"
    ],
    "stream": False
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

// pythonLiteral changes the three constants and nothing else: a string is
// copied whatever it spells, an escaped quote or backslash does not end or
// extend it, and text that is not JSON comes back whole.
func TestPythonLiteralLeavesStringsAndNumbersAlone(t *testing.T) {
	for _, tc := range []struct{ json, python string }{
		{`true`, `True`},
		{`[true, false, null]`, `[True, False, None]`},
		{`{"a": true, "b": {"c": [null, false]}}`, `{"a": True, "b": {"c": [None, False]}}`},
		{`{"true": "false", "null": "null is not None"}`, `{"true": "false", "null": "null is not None"}`},
		// A string ending in an escaped backslash ends at its quote.
		{`{"k": "\\", "v": true}`, `{"k": "\\", "v": True}`},
		// An escaped quote does not end the string, so its true stays.
		{`{"k": "say \"true\"", "v": false}`, `{"k": "say \"true\"", "v": False}`},
		{`{"k": "\\\"null", "v": null}`, `{"k": "\\\"null", "v": None}`},
		{`{"n": 1e+21, "m": -0.5, "i": 256, "u": " "}`, `{"n": 1e+21, "m": -0.5, "i": 256, "u": " "}`},
		{``, ``},
		{`"unterminated true`, `"unterminated true`},
		{`"ends in a backslash\`, `"ends in a backslash\`},
	} {
		if got := pythonLiteral([]byte(tc.json)); got != tc.python {
			t.Errorf("pythonLiteral(%s) = %s, want %s", tc.json, got, tc.python)
		}
	}
}
