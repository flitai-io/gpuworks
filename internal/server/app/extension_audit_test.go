package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Everything a core audit event can say has a text in both languages, and no
// text is left without a value.
//
//	go test -tags tenantguard ./internal/server/app -run TestTheAuditVocabularyHasText
func TestTheAuditVocabularyHasText(t *testing.T) {
	v := (&Host{}).AuditVocabulary()
	want := []string{}
	for _, a := range v.Actions {
		want = append(want, "action."+a.Name)
	}
	for section, names := range map[string][]string{"objectKind": v.ObjectKinds, "result": v.Results, "actorKind": v.ActorKinds} {
		if len(names) == 0 {
			t.Errorf("the vocabulary has no %s", section)
		}
		for _, name := range names {
			want = append(want, section+"."+name)
		}
	}
	slices.Sort(want)
	for _, language := range []string{"en", "zh"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "ui", "src", "i18n", "locales", language, "auditEvents.json"))
		if err != nil {
			t.Fatal(err)
		}
		var texts map[string]any
		if err := json.Unmarshal(raw, &texts); err != nil {
			t.Fatal(err)
		}
		got := localeKeys(t, "", texts)
		slices.Sort(got)
		for _, key := range want {
			if !slices.Contains(got, key) {
				t.Errorf("%s has no text for %s", language, key)
			}
		}
		for _, key := range got {
			if !slices.Contains(want, key) {
				t.Errorf("%s has a text for %s, which no event says", language, key)
			}
		}
	}
}

// localeKeys are the keys of texts, joined with dots, each of which has a text.
func localeKeys(t *testing.T, prefix string, texts map[string]any) []string {
	t.Helper()
	var keys []string
	for name, value := range texts {
		switch value := value.(type) {
		case map[string]any:
			keys = append(keys, localeKeys(t, prefix+name+".", value)...)
		case string:
			if value == "" {
				t.Errorf("%s%s is empty", prefix, name)
			}
			keys = append(keys, prefix+name)
		default:
			t.Errorf("%s%s is no text", prefix, name)
		}
	}
	return keys
}
