package appspec

import (
	"fmt"
	"sort"

	"gopkg.in/yaml.v3"
)

// Problem is one thing wrong with an app's compose file, or with the values
// handed to Resolve. Code is the stable identifier (UPPER_SNAKE, one of the
// Code* constants) and Params its interpolation arguments; Message is an
// English fallback for logs and the command line, never something to match.
// Path is where in the YAML the problem sits ("services.web.ports[0]"), and
// Line and Column the position of that node (0 when there is none).
type Problem struct {
	Path    string
	Line    int
	Column  int
	Code    string
	Params  map[string]string
	Message string
}

func (p Problem) String() string {
	where := p.Path
	if where == "" {
		where = "(file)"
	}
	return fmt.Sprintf("%s: %s: %s", where, p.Code, p.Message)
}

// problems collects every problem of one pass.
type problems struct {
	items []Problem
}

// add records a problem at node n (nil when the problem has no node of its
// own) with params given as key, value pairs.
func (ps *problems) add(n *yaml.Node, path, code, message string, params ...string) {
	p := Problem{Path: path, Code: code, Message: message}
	if n != nil {
		p.Line, p.Column = n.Line, n.Column
	}
	if len(params) > 0 {
		p.Params = make(map[string]string, len(params)/2)
		for i := 0; i+1 < len(params); i += 2 {
			p.Params[params[i]] = params[i+1]
		}
	}
	ps.items = append(ps.items, p)
}

// sorted returns the problems in document order; problems at the same place
// keep the order they were found in.
func (ps *problems) sorted() []Problem {
	out := append([]Problem(nil), ps.items...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Column < out[j].Column
	})
	return out
}
