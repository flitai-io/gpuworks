package dto

import (
	"reflect"
	"strings"
)

// nullRootError refuses a top-level JSON null where dest takes a concrete JSON
// value (an object, array, string, number or boolean): encoding/json treats
// null as a no-op and leaves dest at its zero or pre-populated value
// (GWKS-1238). Self-decoding types (json.RawMessage) and interfaces stay open.
func nullRootError(t reflect.Type, root string) (RequestFieldError, bool) {
	if t == nil {
		return RequestFieldError{}, false
	}
	for t.Kind() == reflect.Pointer {
		if t.Implements(jsonUnmarshalerType) {
			return RequestFieldError{}, false
		}
		t = t.Elem()
	}
	if t.Kind() == reflect.Interface || reflect.PointerTo(t).Implements(jsonUnmarshalerType) || t.Implements(jsonUnmarshalerType) {
		return RequestFieldError{}, false
	}
	expected := RequestTypeName(t)
	if expected == "" {
		return RequestFieldError{}, false
	}
	return RequestFieldError{Field: pathOrBody(root), Expected: expected}, true
}

// normalizeTypeErrorField strips Go's untagged anonymous embedded struct names
// from an encoding/json UnmarshalTypeError.Field path (for example,
// "DeployRequest.model_id" -> "model_id") so fallback field errors always carry
// the JSON path rather than internal Go struct names (GWKS-1240).
func normalizeTypeErrorField(t reflect.Type, field string) string {
	if t == nil || field == "" {
		return field
	}
	parts := strings.Split(field, ".")
	out := make([]string, 0, len(parts))
	cur := t
	for i := range parts {
		seg := parts[i]
		for cur != nil && (cur.Kind() == reflect.Pointer || cur.Kind() == reflect.Slice || cur.Kind() == reflect.Array) {
			cur = cur.Elem()
		}
		if cur == nil {
			out = append(out, parts[i:]...)
			break
		}
		if cur.Kind() == reflect.Map {
			out = append(out, seg)
			cur = cur.Elem()
			continue
		}
		if cur.Kind() != reflect.Struct {
			out = append(out, parts[i:]...)
			break
		}
		if name, next, ok := directStructJSONField(cur, seg); ok {
			out = append(out, name)
			cur = next
			continue
		}
		if embedded, ok := anonymousEmbeddedStruct(cur, seg); ok {
			cur = embedded
			continue
		}
		out = append(out, parts[i:]...)
		break
	}
	if len(out) == 0 {
		return field
	}
	return strings.Join(out, ".")
}

func directStructJSONField(t reflect.Type, seg string) (string, reflect.Type, bool) {
	var foldedName string
	var foldedType reflect.Type
	for i := range t.NumField() {
		sf := t.Field(i)
		tag := sf.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if sf.Anonymous && name == "" {
			embedded := sf.Type
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				continue
			}
		}
		if !sf.IsExported() {
			continue
		}
		if name == "" {
			name = sf.Name
		}
		if name == seg {
			return name, sf.Type, true
		}
		if foldedName == "" && strings.EqualFold(name, seg) {
			foldedName, foldedType = name, sf.Type
		}
	}
	if foldedName != "" {
		return foldedName, foldedType, true
	}
	return "", nil, false
}

func anonymousEmbeddedStruct(t reflect.Type, seg string) (reflect.Type, bool) {
	for i := range t.NumField() {
		sf := t.Field(i)
		tag := sf.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if !sf.Anonymous || name != "" || sf.Name != seg {
			continue
		}
		embedded := sf.Type
		if embedded.Kind() == reflect.Pointer {
			embedded = embedded.Elem()
		}
		if embedded.Kind() == reflect.Struct {
			return embedded, true
		}
	}
	return nil, false
}
