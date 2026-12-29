package main

import (
	"bufio"
	"fmt"
	"path"
	"strings"
)

type rule struct {
	class string
	glob  string
}

func parseRules(text string) ([]rule, error) {
	var out []rule
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		class, glob, ok := strings.Cut(line, "\t")
		if !ok {
			class, glob, _ = strings.Cut(line, " ")
		}
		class, glob = strings.TrimSpace(class), strings.TrimSpace(glob)
		if class != "contract" && class != "decision" {
			return nil, fmt.Errorf("unknown class %q", class)
		}
		if glob == "" {
			return nil, fmt.Errorf("empty glob")
		}
		out = append(out, rule{class: class, glob: glob})
	}
	return out, sc.Err()
}

func matchGlob(glob, name string) bool {
	glob = path.Clean(glob)
	name = path.Clean(name)
	return matchSegments(strings.Split(glob, "/"), strings.Split(name, "/"))
}

// matchSegments matches path segments using path.Match per segment, where a
// "**" segment matches zero or more segments in O(len(globSegs)*len(nameSegs)).
func matchSegments(globSegs, nameSegs []string) bool {
	dp := make([]bool, len(nameSegs)+1)
	dp[0] = true
	for _, g := range globSegs {
		next := make([]bool, len(nameSegs)+1)
		if g == "**" {
			matched := false
			for j := 0; j <= len(nameSegs); j++ {
				if dp[j] {
					matched = true
				}
				next[j] = matched
			}
		} else {
			for j := 1; j <= len(nameSegs); j++ {
				if !dp[j-1] {
					continue
				}
				ok, err := path.Match(g, nameSegs[j-1])
				if err == nil && ok {
					next[j] = true
				}
			}
		}
		dp = next
	}
	return dp[len(nameSegs)]
}

func isTestPath(name string) bool {
	base := path.Base(name)
	return strings.HasSuffix(base, "_test.go") ||
		strings.HasSuffix(base, ".test.ts") ||
		strings.HasSuffix(base, ".test.tsx")
}

func classify(rules []rule, files []string) (contract, decision []string) {
	for _, file := range files {
		if isTestPath(file) {
			continue
		}
		for _, r := range rules {
			if !matchGlob(r.glob, file) {
				continue
			}
			switch r.class {
			case "contract":
				contract = append(contract, file)
			case "decision":
				decision = append(decision, file)
			}
			break
		}
	}
	return contract, decision
}

// contractSatisfied is true when the same diff changes a product doc or an ADR.
// docs-en/ is a translation, not the record.
func contractSatisfied(files []string) bool {
	for _, file := range files {
		if file == "docs" || strings.HasPrefix(file, "docs/") {
			return true
		}
	}
	return false
}
