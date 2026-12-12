package inferencecatalog

import (
	"bytes"
	"strings"
	"testing"
)

func TestPlacementRequireSpecNameRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		want        bool
	}{
		{"omitted", "", false},
		{"false", "require_spec_name: false", false},
		{"true", "require_spec_name: true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := tolerantModel("org/placement-name")
			model.Specs[1].Placement = &Placement{Language: "starlark", Resolver: "def resolve(gpu):\n    return {}\n"}
			addField := func(yaml string) string {
				if tc.field == "" {
					return yaml
				}
				const language = "language: starlark\n"
				index := strings.Index(yaml, language)
				if index < 0 {
					t.Fatalf("missing placement language in catalog fixture: %s", yaml)
				}
				indent := yaml[strings.LastIndexByte(yaml[:index], '\n')+1 : index]
				end := index + len(language)
				return yaml[:end] + indent + tc.field + "\n" + yaml[end:]
			}
			flatYAML, err := MarshalYAML(FlatCatalog{Models: []InferenceModel{model}})
			if err != nil {
				t.Fatal(err)
			}
			flat, err := ParseYAML([]byte(addField(string(flatYAML))))
			if err != nil {
				t.Fatal(err)
			}
			if got := flat.Models[0].Specs[1].Placement.RequireSpecName; got != tc.want {
				t.Fatalf("flat import require_spec_name = %t, want %t", got, tc.want)
			}

			files := tolerantPackage(t, []InferenceModel{model}, func(_, yaml string) string { return addField(yaml) })
			var archive bytes.Buffer
			if err := PackPackage(&archive, files); err != nil {
				t.Fatal(err)
			}
			pkg, err := ReadPackageArchive(&archive)
			if err != nil {
				t.Fatal(err)
			}
			if pkg.Package.Manifest.SchemaVersion != 3 {
				t.Fatalf("schema = %d, want 3", pkg.Package.Manifest.SchemaVersion)
			}
			rows, err := ToFlatStoreModels(pkg.Package.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			got, err := FromFlatStoreModel(rows[0])
			if err != nil {
				t.Fatal(err)
			}
			export, err := MarshalYAML(FlatCatalog{Models: []InferenceModel{got}})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(export), "require_spec_name: true") != tc.want ||
				got.Specs[1].Placement.RequireSpecName != tc.want {
				t.Fatalf("store and export require_spec_name = %t, want %t", got.Specs[1].Placement.RequireSpecName, tc.want)
			}
		})
	}
}
