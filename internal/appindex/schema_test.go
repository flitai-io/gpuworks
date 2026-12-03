package appindex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The published JSON Schema (docs/reference/app-index.schema.json) names
// exactly the fields the Go types read, and requires exactly the ones they
// write without omitempty: the schema cannot drift from the format.
func TestTheJSONSchemaIsTheFormat(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "app-index.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	type object struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	var schema struct {
		object
		Defs map[string]object `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		schema object
		typ    reflect.Type
	}{
		"index":   {schema.object, reflect.TypeOf(Index{})},
		"app":     {schema.Defs["app"], reflect.TypeOf(App{})},
		"version": {schema.Defs["version"], reflect.TypeOf(Version{})},
		"image":   {schema.Defs["image"], reflect.TypeOf(Image{})},
		"file":    {schema.Defs["file"], reflect.TypeOf(File{})},
		"text":    {schema.Defs["text"], reflect.TypeOf(Text{})},
	} {
		var fields, required []string
		for i := 0; i < c.typ.NumField(); i++ {
			tag := c.typ.Field(i).Tag.Get("json")
			key, opts, _ := strings.Cut(tag, ",")
			fields = append(fields, key)
			if opts != "omitempty" {
				required = append(required, key)
			}
		}
		var props []string
		for k := range c.schema.Properties {
			props = append(props, k)
		}
		sort.Strings(fields)
		sort.Strings(props)
		sort.Strings(required)
		want := slices.Clone(c.schema.Required)
		sort.Strings(want)
		if !slices.Equal(fields, props) || !slices.Equal(required, want) {
			t.Errorf("%s: Go fields %v (required %v), schema properties %v (required %v)", name, fields, required, props, want)
		}
	}
}
