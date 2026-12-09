package placement

import (
	"strings"

	"go.starlark.net/syntax"
)

// LaunchFields records which parts of a launch a placement program reads.
// Runtime selection is a node property; only parallel degrees need to be
// checked against the engine's final command.
type LaunchFields struct {
	NodeCount     bool
	RuntimeDriver bool
	ParallelField string
}

// Schema4Field names a field that a schema 3 reader cannot evaluate.
func (f LaunchFields) Schema4Field() string {
	if f.ParallelField != "" {
		return f.ParallelField
	}
	if f.RuntimeDriver {
		return "runtime_driver"
	}
	return ""
}

// InspectLaunchFields accepts aliases of the gpu argument. The placement
// dialect permits selectors and disallows dynamic attribute access.
func InspectLaunchFields(source string) LaunchFields {
	var fields LaunchFields
	if len(source) > MaxSourceBytes || (!strings.Contains(source, "nnodes") && !strings.Contains(source, "runtime_driver") && !strings.Contains(source, "_parallel")) {
		return fields
	}
	file, err := syntax.LegacyFileOptions().Parse("placement.star", source, 0)
	if err != nil {
		return fields // Compile reports the syntax error.
	}
	syntax.Walk(file, func(node syntax.Node) bool {
		if expr, ok := node.(*syntax.DotExpr); ok {
			switch expr.Name.Name {
			case "nnodes":
				fields.NodeCount = true
			case "runtime_driver":
				fields.RuntimeDriver = true
			case "tensor_parallel", "pipeline_parallel", "data_parallel":
				if fields.ParallelField == "" {
					fields.ParallelField = expr.Name.Name
				}
			}
		}
		return true
	})
	return fields
}
