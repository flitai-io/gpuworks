package tokenizer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFitChatIncludesTemplateTokens(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages   []struct{ Content string }
			Generation bool `json:"add_generation_prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Generation || len(body.Messages) != 1 {
			http.Error(w, "bad chat", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]int{"count": 9 + utf8.RuneCountInString(body.Messages[0].Content)})
	}))
	defer s.Close()
	tok := Tokenizer{engine: &Engine{HTTP: s.Client(), BaseURL: s.URL}}
	for _, target := range []int{32, 9, 8} {
		text, err := tok.FitChat(t.Context(), strings.Repeat("界", 76), target)
		if target < 9 {
			if err == nil {
				t.Fatal("accepted a target below the chat overhead")
			}
			continue
		}
		if err != nil || 9+utf8.RuneCountInString(text) != target {
			t.Fatalf("target %d: %q, %v", target, text, err)
		}
	}
}
