package appspec

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The complete example in the reference page (and its English translation)
// is the gpu-burn fixture byte for byte, and the lint notes it shows are the
// ones the fixture produces, so the documentation cannot drift from the
// format.
func TestReferencePageExampleIsTheFixture(t *testing.T) {
	fixture := string(readFixture(t, "gpu-burn"))
	spec := mustParse(t, []byte(fixture))
	var notes []string
	for _, s := range spec.Services {
		for _, path := range s.IgnoredOnPlatform {
			notes = append(notes, "note: "+path+": accepted, ignored on the platform: "+IgnoredReason(path))
		}
	}
	for _, page := range []string{"docs", "docs-en"} {
		file := filepath.Join("..", "..", page, "reference", "app-format.md")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		start := strings.Index(text, "```yaml\nname: gpu-burn\n")
		if start < 0 {
			t.Fatalf("%s: no complete example", file)
		}
		body := text[start+len("```yaml\n"):]
		end := strings.Index(body, "```\n")
		if end < 0 || body[:end] != fixture {
			t.Fatalf("%s: the complete example is not testdata/gpu-burn/compose.yaml", file)
		}
		var shown []string
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "note: ") {
				shown = append(shown, line)
			}
		}
		if strings.Join(shown, "\n") != strings.Join(notes, "\n") {
			t.Fatalf("%s: lint notes =\n%s\nwant\n%s", file, strings.Join(shown, "\n"), strings.Join(notes, "\n"))
		}
	}
}

// The result file example of the reference page (and its translation) is
// one the parser takes, the very result the tests read.
func TestReferencePageResultExampleParses(t *testing.T) {
	want, problem := ParseResult([]byte(resultExample))
	if problem != nil {
		t.Fatal(problem)
	}
	for _, page := range []string{"docs", "docs-en"} {
		file := filepath.Join("..", "..", page, "reference", "app-format.md")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		start := strings.Index(text, "```json\n{\n  \"schema\": 1,")
		if start < 0 {
			t.Fatalf("%s: no result file example", file)
		}
		body := text[start+len("```json\n"):]
		body = body[:strings.Index(body, "```\n")]
		got, problem := ParseResult([]byte(body))
		if problem != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: the example reads %+v %v, want the tests' example", file, got, problem)
		}
	}
}

// Every excerpt in the reference page (and its translation) that shows
// services uses only what the format takes: parsed as a file, it has no
// problem but the ones of being an excerpt, namely leaving out the
// top-level x-gpuworks fields and showing services of two apps side by
// side. Excerpts of a single key (ports, a job, ...) are not files and are
// left out.
func TestReferencePageServiceExcerptsParse(t *testing.T) {
	excerpt := func(p Problem) bool {
		switch p.Code {
		case CodeFieldRequired:
			return p.Path == "x-gpuworks" || (strings.HasPrefix(p.Path, "x-gpuworks.") && strings.Count(p.Path, ".") == 1)
		case CodeResidentExtra:
			return true
		}
		return false
	}
	for _, page := range []string{"docs", "docs-en"} {
		file := filepath.Join("..", "..", page, "reference", "app-format.md")
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		rest := string(b)
		for {
			start := strings.Index(rest, "```yaml\n")
			if start < 0 {
				break
			}
			rest = rest[start+len("```yaml\n"):]
			end := strings.Index(rest, "```\n")
			if end < 0 {
				t.Fatalf("%s: unterminated yaml block", file)
			}
			block := rest[:end]
			rest = rest[end:]
			if !strings.HasPrefix(block, "services:\n") && !strings.Contains(block, "\nservices:\n") {
				continue
			}
			text := block
			if !strings.HasPrefix(block, "name: ") {
				text = "name: excerpt\n" + block
			}
			_, problems := Parse([]byte(text))
			for _, p := range problems {
				if !excerpt(p) {
					t.Errorf("%s: the excerpt\n%s\nhas a problem: %v", file, block, p)
				}
			}
			checked++
		}
		if checked < 4 {
			t.Fatalf("%s: checked %d excerpts with services, want at least 4", file, checked)
		}
	}
}
