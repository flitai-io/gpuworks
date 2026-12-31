package inferencecatalog

import (
	"strings"
	"testing"
)

func TestSpecGuidesRequireExplicitOwnership(t *testing.T) {
	const shared = "## **Measurements**\n\nWorkload and [source][1].\n\n[1]: https://example.org/"
	const header = "<!-- gpuworks:guides -->\n"
	const begin = "<!-- gpuworks:spec upstream:aa upstream:bb -->\n"
	const end = "<!-- gpuworks:end -->\n"
	legacy := "# Model\n\n## Run (`aa`)\n\n" + shared
	if doc, got, err := SpecGuides(legacy); err != nil || got != nil || doc != legacy {
		t.Fatal("legacy model guide must stay intact")
	}
	full, items, err := SpecGuides(header + "# Model\n" + begin + shared + "\n" + end)
	if err != nil || full != "# Model\n"+shared+"\n" || len(items) != 2 || items["upstream:aa"] != shared+"\n" || items["upstream:bb"] != items["upstream:aa"] || items["user:aa"] != "" {
		t.Fatalf("guide missing shared context or crossed sources: %q %v %v", full, items, err)
	}
	for _, bad := range []string{begin + shared, begin + end, begin + begin + shared + end, strings.Repeat(begin+shared+"\n"+end, 2), end} {
		if text, got, err := SpecGuides(header + bad); err == nil || got != nil || text != header+bad {
			t.Fatal("invalid annotations must never partially attach")
		}
	}
}
