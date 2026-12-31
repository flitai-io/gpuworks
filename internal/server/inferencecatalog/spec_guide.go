package inferencecatalog

import (
	"fmt"
	"strings"
)

// SpecGuides reads only explicitly delimited, self-contained guides. Other
// READMEs belong to the model, even when a catalog contains only one spec.
func SpecGuides(text string) (string, map[string]string, error) {
	const header = "<!-- gpuworks:guides -->"
	first, rest, _ := strings.Cut(text, "\n")
	if strings.TrimSuffix(first, "\r") != header {
		return text, nil, nil
	}
	var full, section strings.Builder
	var keys []string
	guides := make(map[string]string)
	for line := range strings.Lines(rest) {
		directive := strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(directive, "<!-- gpuworks:spec ") && strings.HasSuffix(directive, " -->"):
			if keys != nil {
				return text, nil, fmt.Errorf("nested spec guide")
			}
			keys = strings.Fields(strings.TrimSuffix(strings.TrimPrefix(directive, "<!-- gpuworks:spec "), " -->"))
			if len(keys) == 0 {
				return text, nil, fmt.Errorf("empty spec selector")
			}
		case directive == "<!-- gpuworks:end -->":
			if keys == nil || strings.TrimSpace(section.String()) == "" {
				return text, nil, fmt.Errorf("empty or unmatched spec guide")
			}
			for _, key := range keys {
				source, name, ok := strings.Cut(key, ":")
				if !ok || source == "" || name == "" || guides[key] != "" {
					return text, nil, fmt.Errorf("invalid or repeated spec guide %q", key)
				}
				guides[key] = section.String()
			}
			keys = nil
			section.Reset()
		case strings.HasPrefix(directive, "<!-- gpuworks:"):
			return text, nil, fmt.Errorf("unknown spec guide directive")
		default:
			full.WriteString(line)
			if keys != nil {
				section.WriteString(line)
			}
		}
	}
	if keys != nil || len(guides) == 0 {
		return text, nil, fmt.Errorf("incomplete spec guides")
	}
	return full.String(), guides, nil
}
