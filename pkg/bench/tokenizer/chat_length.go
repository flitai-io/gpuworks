package tokenizer

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// FitChat adjusts a synthetic user message before timing starts. Counting
// the rendered chat includes role markers and the assistant generation prompt.
func (t *Tokenizer) FitChat(ctx context.Context, text string, target int) (string, error) {
	if t == nil || t.engine == nil {
		return text, nil
	}
	count := func(content string) (int, error) {
		e := t.engine
		var out struct {
			Count  *int  `json:"count"`
			Tokens []int `json:"tokens"`
		}
		status, err := e.post(ctx, e.prefix+"/tokenize", map[string]any{"model": e.Model, "messages": []map[string]string{{"role": "user", "content": content}}, "add_generation_prompt": true}, &out)
		if err != nil {
			return 0, err
		}
		if status != http.StatusOK {
			return 0, fmt.Errorf("chat tokenization returned HTTP %d", status)
		}
		if out.Count != nil && *out.Count > 0 {
			return *out.Count, nil
		}
		if len(out.Tokens) > 0 {
			return len(out.Tokens), nil
		}
		return 0, fmt.Errorf("tokenizer did not report the rendered chat length")
	}
	n, err := count(text)
	if err != nil || n == target {
		return text, err
	}
	floor, err := count("")
	if err != nil {
		return "", err
	}
	if target < floor {
		return "", fmt.Errorf("target ISL %d is below the %d tokens in the model's empty chat template", target, floor)
	}
	if target == floor {
		return "", nil
	}
	runes := []rune(text)
	lo, hi := 0, len(runes)
	best, bestN := "", floor
	if n < target {
		best, bestN = text, n
		lo = hi
	}
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		candidate := string(runes[:mid])
		n, err = count(candidate)
		if err != nil {
			return "", err
		}
		if n == target {
			return candidate, nil
		}
		if n < target {
			lo = mid
			best, bestN = candidate, n
		} else {
			hi = mid - 1
		}
	}
	// Fill a gap left by a multi-token character; always check the join
	// because BPE may merge the first padding token with the preceding text.
	for _, piece := range []string{" x", " 1", " a"} {
		candidate := best + strings.Repeat(piece, target-bestN)
		n, err = count(candidate)
		if err != nil {
			return "", err
		}
		if n == target {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not generate a chat prompt of exactly %d tokens (closest shorter sample %d); choose a different ISL or tokenizer source", target, bestN)
}
