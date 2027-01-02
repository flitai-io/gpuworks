package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Who owns a derived rank is answered by the scopes in the model_rank_*.go
// files. A query elsewhere that names the table would be a second copy of one
// of those rules.
func TestLocalRankLinksAreReadInOnePlace(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		switch {
		case strings.HasSuffix(name, "_test.go"), strings.HasPrefix(name, "model_rank_"),
			name == "migrations.go", // creates the table
			name == "deleters.go":   // declares what removing a source file deletes
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"local_rank_links", "LocalRankLink{"} {
			if strings.Contains(string(source), table) {
				t.Errorf("%s names %s: use a scope of model_rank_link.go", name, table)
			}
		}
	}
}
