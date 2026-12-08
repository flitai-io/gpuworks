package benchrun

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gpuworks.ai/gpuworks/pkg/bench/loadgen"
	"gpuworks.ai/gpuworks/pkg/bench/tokenizer"
)

// The XRE r1 tokenizer drops unknown IDs and returns 200 with an empty
// prompt. Its chat template adds eight tokens to a single user message.
func TestRandomChatWithEmptyOutOfRangeDecode(t *testing.T) {
	for _, source := range []string{"engine", "auto"} {
		t.Run(source, func(t *testing.T) {
			var highTokenSampled atomic.Bool
			var chats atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Prompt     string
					Tokens     []int
					Messages   []loadgen.Message
					Generation bool `json:"add_generation_prompt"`
					MaxTokens  int  `json:"max_tokens"`
					Stream     bool
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				if r.URL.Path == "/v1/detokenize" {
					var b strings.Builder
					for _, id := range req.Tokens {
						switch {
						case id == 198:
							b.WriteByte('\n')
						case id == 0:
							b.WriteByte('!')
						case id < 4000 && id != 2048:
							fmt.Fprintf(&b, " w%d", id)
							if len(req.Tokens) > 32 && id > 2048 {
								highTokenSampled.Store(true)
							}
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"prompt": b.String()})
					return
				}
				if r.URL.Path == "/v1/tokenize" && req.Prompt == "\n" {
					fmt.Fprint(w, `{"count":1,"tokens":[198]}`)
					return
				}
				if len(req.Messages) != 1 || req.Messages[0].Role != "user" {
					http.Error(w, "expected a single user message", 400)
					return
				}
				count := 8 + len(strings.Fields(req.Messages[0].Content))
				switch r.URL.Path {
				case "/v1/tokenize":
					if !req.Generation {
						http.Error(w, "missing generation prompt", 400)
						return
					}
					fmt.Fprintf(w, `{"count":%d}`, count)
				case "/v1/chat/completions":
					chats.Add(1)
					if !req.Stream || req.MaxTokens != 32 || count != 32 {
						t.Errorf("chat stream=%v, output budget=%d, rendered input=%d", req.Stream, req.MaxTokens, count)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
					fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":32}}\n\ndata: [DONE]\n\n", count)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			ref := tokenizer.EngineRef
			if source == "auto" {
				ref += testTokenizerRef(t)
			}
			rec := &recorder{}
			Execute(t.Context(), Run{Model: "m", TokenizerRef: ref, Client: loadgen.Client{BaseURL: server.URL},
				Dataset: json.RawMessage(`{"kind":"random","seed":42,"ignore_eos":true}`),
				Search:  json.RawMessage(`{"concurrency":1,"isl":[32],"osl":[32],"requests_per_point_multiplier":3,"warmup_requests":1}`)}, rec.hooks())
			points := rec.points(t)
			if len(points) != 1 || points[0].Success != 3 || points[0].ActualISL != 32 || points[0].ActualOSL != 32 || chats.Load() != 4 || !highTokenSampled.Load() {
				t.Fatalf("final status=%s %s, points=%d, chats=%d, sampled past empty special token=%v", rec.last().State, rec.last().Message, len(points), chats.Load(), highTokenSampled.Load())
			}
		})
	}
}
