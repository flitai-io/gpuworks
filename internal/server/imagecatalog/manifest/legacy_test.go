package manifest

import (
	"bytes"
	"strings"
	"testing"
)

func TestLegacyCatalogSelection(t *testing.T) {
	raw := []byte(`{"schema_version":5,"catalog_version":"2026-11-26.0123abcd","series":[{"name":"runner","versions":[
 {"image_ref":"runner:manual","auto_select":"manual","registry_sources":["quay.io/team/runner:manual"]},
 {"image_ref":"runner:partial","arch":"multi","auto_select":"arm64"},
 {"image_ref":"runner:general","arch":"amd64","size_bytes":9000,"download_size_bytes":4200},
 {"image_ref":"runner:retired","auto_select":"manual","deprecated":true,"deprecated_since":"earlier"}]}]}`)
	body, err := LegacyCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	if !m.IsLegacyProjection() || m.SHA256 == "" {
		t.Fatalf("unexpected legacy identity %v %s", m.SchemaVersion, m.CatalogVersion)
	}
	versions := m.Series[0].Versions
	for i, want := range []bool{true, false, false, true} {
		if versions[i].Deprecated != want || versions[i].AutoSelect != "" {
			t.Errorf("%s: deprecated=%t auto_select=%q", versions[i].ImageRef, versions[i].Deprecated, versions[i].AutoSelect)
		}
	}
	if versions[2].DownloadBytes != 0 || versions[2].SizeBytes != 9000 {
		t.Fatal("schema 3 must omit registry download measurements and preserve archive sizes")
	}
	if versions[0].DeprecatedSince != strings.TrimSuffix(m.CatalogVersion, legacyVersionSuffix) || versions[3].DeprecatedSince != "earlier" {
		t.Fatalf("version %q, deprecated since %q / %q", m.CatalogVersion, versions[0].DeprecatedSince, versions[3].DeprecatedSince)
	}
	if versions[1].Arch != "multi" || len(versions[0].RegistrySources) != 1 || versions[0].RegistrySources[0] != "quay.io/team/runner:manual" {
		t.Fatal("lost multi-platform support or template pull sources")
	}
}

func TestLegacyProjectionMarkers(t *testing.T) {
	old := "schema3." + strings.Repeat("a", 64)
	for _, tc := range []struct {
		schema  int
		version string
		want    bool
	}{
		{3, old, true},
		{3, "2026-11-26.0123abcd-schema3", true},
		{3, "local-release-schema3", false},
		{3, "2026-11-26.0123abcg-schema3", false},
		{3, "2026-11-26.0123abcde-schema3", false},
		{3, "schema3." + strings.Repeat("g", 64), false},
		{3, "2026-11-26.0123abcd", false},
		{4, old, false},
		{4, "release-schema3", false},
	} {
		m := Manifest{SchemaVersion: tc.schema, CatalogVersion: tc.version}
		if got := m.IsLegacyProjection(); got != tc.want {
			t.Errorf("schema %d version %q: got %t, want %t", tc.schema, tc.version, got, tc.want)
		}
	}
}

func TestLegacyCatalogWithCustomVersion(t *testing.T) {
	body, err := LegacyCatalog([]byte(`{"schema_version":4,"catalog_version":"local","series":[{"name":"runner","versions":[{"image_ref":"runner:local"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	m, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	if !m.IsLegacyProjection() {
		t.Fatalf("unrecognized generated projection %q", m.CatalogVersion)
	}
}

func TestCompatibilityCatalogsIgnoreChangesToDownloadSizes(t *testing.T) {
	first := []byte(`{"schema_version":5,"catalog_version":"2026-11-26.0123abcd","series":[{"name":"runner","versions":[
{"image_ref":"runner:manual","auto_select":"manual","registry_digest":"sha256:1111111111111111111111111111111111111111111111111111111111111111","download_size_bytes":4200}]}]}`)
	second := bytes.ReplaceAll(bytes.ReplaceAll(first, []byte("4200"), []byte("4201")), []byte("0123abcd"), []byte("89abcdef"))
	for _, tc := range []struct {
		name    string
		schema  int
		project func([]byte) ([]byte, error)
	}{
		{"legacy", 3, LegacyCatalog},
		{"runner", RunnerSchema, func(body []byte) ([]byte, error) {
			m, err := Parse(body)
			if err != nil {
				return nil, err
			}
			return RunnerCatalog(m)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := func(body []byte) []byte {
				t.Helper()
				result, err := tc.project(body)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			a, b := project(first), project(second)
			if !bytes.Equal(a, b) || bytes.Equal(a, project(bytes.Replace(first, []byte("runner:manual"), []byte("runner:r2"), 1))) {
				t.Fatal("compatibility version must track only the projected content")
			}
			parsed, err := Parse(a)
			if err != nil || parsed.SchemaVersion != tc.schema {
				t.Fatalf("schema %d: %v", parsed.SchemaVersion, err)
			}
			row := parsed.Series[0].Versions[0]
			if row.DownloadBytes != 0 || (tc.schema == RunnerSchema && (row.AutoSelect != "manual" || row.RegistryDigest == "" || row.Deprecated)) {
				t.Fatalf("compatibility row: %+v", row)
			}
		})
	}
}
