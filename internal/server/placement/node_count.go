package placement

import (
	"strings"

	"go.starlark.net/syntax"
)

// ReadsNodeCount reports whether a resolver constrains the number of nodes.
// A fixed distributed request must satisfy that contract before it is saved.
// Inspect selectors so a field mentioned in a rejection or comment has no effect.
func ReadsNodeCount(source string) bool {
	if len(source) > MaxSourceBytes || !strings.Contains(source, "nnodes") {
		return false
	}
	file, err := syntax.LegacyFileOptions().Parse("placement.star", source, 0)
	if err != nil {
		return false // Compile reports invalid programs at catalog import.
	}
	usesNodes := false
	syntax.Walk(file, func(node syntax.Node) bool {
		if dot, ok := node.(*syntax.DotExpr); ok && dot.Name.Name == "nnodes" {
			usesNodes = true
		}
		return !usesNodes
	})
	return usesNodes
}
