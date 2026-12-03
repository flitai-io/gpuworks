package appspec

import (
	"slices"
	"testing"
)

// The precedence example of Semantic Versioning 2.0.0, item 11, in order;
// build metadata takes no part in it.
func TestVersionsOrderBySemanticVersioning(t *testing.T) {
	ordered := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2",
		"1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "2.0.0", "10.0.0"}
	for i := range ordered {
		for j := range ordered {
			got, ok := CompareVersions(ordered[i], ordered[j])
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if !ok || got != want {
				t.Fatalf("Compare(%s, %s) = %d %v, want %d", ordered[i], ordered[j], got, ok, want)
			}
		}
	}
	if c, ok := CompareVersions("1.0.0+build.1", "1.0.0+build.2"); !ok || c != 0 {
		t.Fatalf("build metadata compared: %d %v", c, ok)
	}
	for _, bad := range []string{"", "1", "1.0", "v1.0.0", "01.0.0", "1.0.0-", "1.0.0-01", "1.0.0+", "1.0.0 ", "1.0.0-a..b",
		"99999999999999999999.0.0", "1.0.0-" + string(make([]byte, 70))} {
		if ValidVersion(bad) {
			t.Errorf("%q is a version", bad)
		}
	}
	if _, ok := CompareVersions("1.0.0", "x"); ok {
		t.Fatal("compared a non-version")
	}
}

// The platform's release number comes from its version string, whatever
// follows it; a development build has none and satisfies every
// requirement.
func TestPlatformReleaseAndRequirements(t *testing.T) {
	for in, want := range map[string]Release{
		"v26.12.0":              {26, 12, 0},
		"v26.12.3-5-gabc1234":   {26, 12, 3},
		"26.12":                 {26, 12, 0},
		"v27.1.0-rc.1":          {27, 1, 0},
		"v26.12.0-dirty":        {26, 12, 0},
		"v26.11.4+ee":           {26, 11, 4},
		" v26.12.1 ":            {26, 12, 1},
		"v100.200.300-whatever": {100, 200, 300},
	} {
		got, ok := PlatformRelease(in)
		if !ok || got != want {
			t.Errorf("PlatformRelease(%q) = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, dev := range []string{"dev", "none", "9a1f95b95", ""} {
		if _, ok := PlatformRelease(dev); ok {
			t.Errorf("%q has a release number", dev)
		}
	}
	for in, want := range map[string]bool{
		"dev": true, "": true, "v26.11.0-3304-g6c159980d": true, "v26.12.0-dirty": true, "v26.12.0-1-g9a1f95b-dirty": true,
		"v26.12.0": false, "v27.1.0-rc.1": false, "v26.11.4+ee": false, "v26.12.0-dev.1": false, " v26.12.1 ": false,
	} {
		if got := DevelopmentBuild(in); got != want {
			t.Errorf("DevelopmentBuild(%q) = %v, want %v", in, got, want)
		}
	}
	cases := []struct {
		req     string
		release string
		allows  bool
	}{
		{">=26.12", "v26.12.0", true},
		{">=26.12", "v26.11.4", false},
		{">=26.12.1", "v26.12.0", false},
		{">=26.12.1", "v26.12.1-3-gabc", true},
		{">26.12", "v26.12.0", false},
		{">26.12", "v26.12.1", true},
		{">=26.12, <27.0", "v27.0.0", false},
		{">=26.12,<27.0", "v26.12.9", true},
		{"<=26.12", "v26.12.0", true},
		{"=26.12.2", "v26.12.2", true},
		{"=26.12.2", "v26.12.3", false},
		{">=99.1", "dev", true},
		// A build after a tag, or from a dirty tree, is a development build:
		// it satisfies every requirement, whatever tag it follows.
		{">=26.12", "v26.11.0-3304-g6c159980d", true},
		{">=26.12", "v26.11.0-3304-g6c159980d-dirty", true},
		{">=26.12", "v26.11.0-dirty", true},
		{">=27.1", "v26.12.3-5-gabc1234", true},
		// A release tag with a prerelease or build suffix is its release.
		{">=26.12", "v26.11.0-rc.1", false},
		{">=26.12", "v26.11.4+ee", false},
		{">=26.12", "v26.12.0-dev.1", true},
		{">=26.12.1", "v26.12.0-dev.1", false},
	}
	for _, c := range cases {
		r, err := ParseRequirement(c.req)
		if err != nil {
			t.Fatalf("%q: %v", c.req, err)
		}
		if got := r.AllowsPlatform(c.release); got != c.allows {
			t.Errorf("%q allows %s = %v, want %v", c.req, c.release, got, c.allows)
		}
	}
	for _, bad := range []string{"26.12", ">=26", ">= v26.12", "~26.12", ">=26.12,", ">=26.12.0.1", ">=026.12"} {
		if _, err := ParseRequirement(bad); err == nil {
			t.Errorf("%q parses", bad)
		}
	}
	if r, err := ParseRequirement(""); err != nil || !r.Empty() || !r.AllowsPlatform("v1.0.0") {
		t.Fatalf("empty requirement: %v %v", r, err)
	}
}

// A file names its version, what it requires of the platform and how its
// data takes other versions; each is checked with its own code.
func TestVersionRequiresAndDataOptionsLint(t *testing.T) {
	volume := `volumes: ["${GPUWORKS_APP_DATA:-./data}:/data"]`
	spec := mustParse(t, []byte(doc("version: \"1.2.0-rc.1\"\nrequires: {platform: \">=26.12\"}\ndata: {prefer: shared, downgrade: refused, shared_across_versions: true}\n",
		webService(volume))))
	if spec.Version != "1.2.0-rc.1" || spec.Requires.Platform != ">=26.12" || !spec.RefusesDowngrade() || !spec.VersionsShareData() {
		t.Fatalf("spec = %+v data %+v", spec, spec.Data)
	}
	if spec.PlatformRequirement().AllowsPlatform("v26.11.0") {
		t.Fatal("26.11 satisfies >=26.12")
	}
	plain := mustParse(t, []byte(doc("data: {prefer: shared}\n", webService(volume))))
	if plain.Version != "" || plain.RefusesDowngrade() || plain.VersionsShareData() || plain.Data.Downgrade != DowngradeAllowed {
		t.Fatalf("defaults: %+v %+v", plain, plain.Data)
	}
	if noData := mustParse(t, []byte(doc("", webService()))); !noData.VersionsShareData() || noData.RefusesDowngrade() {
		t.Fatal("an app without data shares nothing and refuses nothing")
	}
	for meta, code := range map[string]string{
		"version: 1.0\n":                                        CodeVersionInvalid, // a YAML number, not a string
		"version: \"v1.0.0\"\n":                                 CodeVersionInvalid,
		"version: 2\n":                                          CodeVersionInvalid,
		"requires: {platform: \"26.12\"}\n":                     CodeRequiresPlatform,
		"requires: {platform: \"\"}\n":                          CodeRequiresPlatform,
		"requires: {core: \">=1.0\"}\n":                         CodeExtensionKeyUnknown,
		"requires: [platform]\n":                                CodeWrongType,
		"data: {prefer: shared, downgrade: never}\n":            CodeDataDowngrade,
		"data: {prefer: shared, shared_across_versions: yes}\n": CodeWrongType,
	} {
		_, problems := Parse([]byte(doc(meta, webService(volume))))
		var codes []string
		for _, p := range problems {
			codes = append(codes, p.Code)
		}
		if !slices.Contains(codes, code) {
			t.Errorf("%q: problems %v, want %s", meta, codes, code)
		}
	}
}
