package dto

import (
	"encoding/json"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

type probeRow struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

type probe struct {
	Rows []probeRow        `json:"rows,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

// A value read at a path inside a larger request names what it refuses from
// the request's root, with the code and params the API answers it with.
//
// go test ./internal/server/api/dto -run TestDecodeAtNamesTheRefusalFromTheRequestRoot -count=1
func TestDecodeAtNamesTheRefusalFromTheRequestRoot(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      RequestFieldError
		code      string
		params    map[string]any
	}{
		{"an undeclared key", `{"rows":[{"path":"/a"},{"path":"/b","readonly":true}]}`,
			RequestFieldError{Field: "deployment.overrides.rows[1].readonly", Unknown: true, Accepted: []string{"path", "read_only"}, Suggest: "deployment.overrides.rows[1].read_only"}, messages.ErrorRequestFieldUnknown,
			map[string]any{"field": "deployment.overrides.rows[1].readonly", "accepted": []string{"path", "read_only"}, "did_you_mean": "deployment.overrides.rows[1].read_only"}},
		{"a value of the wrong type", `{"env":{"FLAG":1}}`,
			RequestFieldError{Field: "deployment.overrides.env.FLAG", Expected: "string"}, messages.ErrorRequestFieldType,
			map[string]any{"field": "deployment.overrides.env.FLAG", "expected": "string"}},
		{"a field stated twice in two cases", `{"rows":[{"path":"/a","read_only":true,"READ_ONLY":false}]}`,
			RequestFieldError{Field: "deployment.overrides.rows[0].READ_ONLY", Duplicate: true}, messages.ErrorRequestFieldDuplicate,
			map[string]any{"field": "deployment.overrides.rows[0].READ_ONLY"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out probe
			field, refused, err := DecodeRequestAt([]byte(tc.raw), &out, true, "deployment.overrides")
			if err != nil || !refused || !reflect.DeepEqual(field, tc.want) {
				t.Fatalf("DecodeAt = %+v refused=%v err=%v, want %+v", field, refused, err, tc.want)
			}
			if field.Code() != tc.code || !reflect.DeepEqual(field.Params(), tc.params) || field.Message() == "" {
				t.Fatalf("answered %s %v %q, want %s %v", field.Code(), field.Params(), field.Message(), tc.code, tc.params)
			}
		})
	}
	var out probe
	if field, refused, err := DecodeRequestAt([]byte(`{"rows":[{"path":"/a","read_only":true}],"env":{"A":"1"}}`), &out, true, "deployment.overrides"); refused || err != nil ||
		len(out.Rows) != 1 || !out.Rows[0].ReadOnly || out.Env["A"] != "1" {
		t.Fatalf("a declared value = %+v %+v refused=%v err=%v", out, field, refused, err)
	}
}

func TestClosestJSONNameSuggestsWhatAnUnknownKeyMeant(t *testing.T) {
	accepted := []string{"engine", "model_id", "name", "replicas", "template_id", "template_spec_name", "template_spec_source"}
	for key, want := range map[string]string{
		"spec_name": "template_spec_name", // a whole-word suffix: the assistant's real mistake
		"repilcas":  "replicas",           // a slip of the fingers
		"modelid":   "model_id",
		"template":  "",         // a prefix of three keys: no single meaning
		"gpu_count": "",         // nothing close
		"Replicas":  "replicas", // keys match case-insensitively, as decoding does
	} {
		if got := closestJSONName(key, accepted); got != want {
			t.Errorf("%q: %q, want %q", key, got, want)
		}
	}
}

func TestDecodeRequestRejectsTopLevelNullForTypedTargets(t *testing.T) {
	for _, raw := range []string{"null", "  null\n"} {
		var out probe
		field, refused, err := DecodeRequest([]byte(raw), &out, true)
		want := RequestFieldError{Field: "body", Expected: "object"}
		if err != nil || !refused || !reflect.DeepEqual(field, want) {
			t.Fatalf("DecodeRequest(%q) into struct = %+v refused=%v err=%v, want %+v", raw, field, refused, err, want)
		}
		field, refused, err = DecodeRequestAt([]byte(raw), &out, true, "deployment.overrides")
		wantAt := RequestFieldError{Field: "deployment.overrides", Expected: "object"}
		if err != nil || !refused || !reflect.DeepEqual(field, wantAt) {
			t.Fatalf("DecodeRequestAt(%q) = %+v refused=%v err=%v, want %+v", raw, field, refused, err, wantAt)
		}
		var list []int
		field, refused, err = DecodeRequest([]byte(raw), &list, true)
		wantList := RequestFieldError{Field: "body", Expected: "array"}
		if err != nil || !refused || !reflect.DeepEqual(field, wantList) {
			t.Fatalf("DecodeRequest(%q) into slice = %+v refused=%v err=%v, want %+v", raw, field, refused, err, wantList)
		}
	}
	// Concatenated values starting with null stay a syntax/multi-value body error.
	var out probe
	if _, refused, err := DecodeRequest([]byte("null {}"), &out, true); refused || err == nil {
		t.Fatalf("DecodeRequest(null {}) = refused=%v err=%v, want non-nil err", refused, err)
	}
	// Open/self-decoding targets (json.RawMessage, any) and nested null fields stay allowed.
	var rawMsg json.RawMessage
	if field, refused, err := DecodeRequest([]byte("null"), &rawMsg, true); refused || err != nil {
		t.Fatalf("DecodeRequest(null) into json.RawMessage = %+v refused=%v err=%v", field, refused, err)
	}
	var open any
	if field, refused, err := DecodeRequest([]byte("null"), &open, true); refused || err != nil {
		t.Fatalf("DecodeRequest(null) into any = %+v refused=%v err=%v", field, refused, err)
	}
	if field, refused, err := DecodeRequest([]byte(`{"rows":null}`), &out, true); refused || err != nil {
		t.Fatalf("DecodeRequest(nested null) = %+v refused=%v err=%v", field, refused, err)
	}
}

func TestDecodeRequestReportsJSONFieldPathForEmbeddedAndUnsignedNumbers(t *testing.T) {
	type uintProbe struct {
		IDs []uint `json:"ids"`
		Big uint64 `json:"big"`
	}
	for _, tc := range []struct {
		name string
		raw  string
		dest func() any
		want RequestFieldError
	}{
		{
			name: "evaluate negative model_id uses JSON field name",
			raw:  `{"model_id":-1}`,
			dest: func() any { return &EvaluateRequest{} },
			want: RequestFieldError{Field: "model_id", Expected: "number"},
		},
		{
			name: "deploy negative model_id matches evaluate",
			raw:  `{"model_id":-1}`,
			dest: func() any { return &DeployRequest{} },
			want: RequestFieldError{Field: "model_id", Expected: "number"},
		},
		{
			name: "evaluate string model_id",
			raw:  `{"model_id":"1"}`,
			dest: func() any { return &EvaluateRequest{} },
			want: RequestFieldError{Field: "model_id", Expected: "number"},
		},
		{
			name: "evaluate fractional model_id",
			raw:  `{"model_id":1.5}`,
			dest: func() any { return &EvaluateRequest{} },
			want: RequestFieldError{Field: "model_id", Expected: "integer"},
		},
		{
			name: "evaluate negative deployment_id",
			raw:  `{"deployment_id":-3}`,
			dest: func() any { return &EvaluateRequest{} },
			want: RequestFieldError{Field: "deployment_id", Expected: "number"},
		},
		{
			name: "slice of uint names offending element index",
			raw:  `{"ids":[1,-2]}`,
			dest: func() any { return &uintProbe{} },
			want: RequestFieldError{Field: "ids[1]", Expected: "number"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field, refused, err := DecodeRequest([]byte(tc.raw), tc.dest(), true)
			if err != nil || !refused || !reflect.DeepEqual(field, tc.want) {
				t.Fatalf("DecodeRequest(%s) = %+v refused=%v err=%v, want %+v", tc.raw, field, refused, err, tc.want)
			}
		})
	}
	// MaxUint64 fits uint64 and must not be rejected by Int64 checks.
	var up uintProbe
	if field, refused, err := DecodeRequest([]byte(`{"big":18446744073709551615}`), &up, true); refused || err != nil || up.Big != ^uint64(0) {
		t.Fatalf("MaxUint64 decode = %+v %+v refused=%v err=%v", up, field, refused, err)
	}
	// Defense in depth: normalizeTypeErrorField strips embedded Go struct names
	// from encoding/json UnmarshalTypeError.Field paths directly.
	type inner struct {
		ModelID uint `json:"model_id"`
	}
	type middle struct {
		inner
	}
	type outer struct {
		middle
		Child struct {
			inner
		} `json:"child"`
	}
	if got := normalizeTypeErrorField(reflect.TypeOf(&EvaluateRequest{}), "DeployRequest.model_id"); got != "model_id" {
		t.Fatalf("normalizeTypeErrorField(EvaluateRequest) = %q, want model_id", got)
	}
	if got := normalizeTypeErrorField(reflect.TypeOf(&outer{}), "middle.inner.model_id"); got != "model_id" {
		t.Fatalf("normalizeTypeErrorField(nested embedded) = %q, want model_id", got)
	}
	if got := normalizeTypeErrorField(reflect.TypeOf(&outer{}), "child.inner.model_id"); got != "child.model_id" {
		t.Fatalf("normalizeTypeErrorField(child embedded) = %q, want child.model_id", got)
	}
}
