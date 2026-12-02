package kit

import (
	"encoding/json"
	"html/template"
	"io/fs"
)

// Kind is one job's records as the viewer reads and shows them. The job's
// name is the kind: the directory below runs/ its records sit in and the
// "job" field of each result.json. Build one with NewKind.
type Kind struct {
	// Job is the job's name ("burn").
	Job string
	// Title names the kind in the run list and on its runs' pages.
	Title Text
	// Detail holds the kind's detail template: a file defining "content",
	// rendered inside the shared layout with a DetailPage.
	Detail     fs.FS
	DetailFile string
	// Messages are the kind's own strings, merged over the shared ones on
	// its runs' pages.
	Messages map[string]Text
	// Funcs are extra template functions for the detail template.
	Funcs template.FuncMap

	decode    func([]byte) (any, error)
	summarize func(any) Summary
}

// NewKind completes k for records of type R (a struct embedding Header):
// the viewer decodes each result.json of the kind into an R and gives the
// list summarize's columns of it.
func NewKind[R any](k Kind, summarize func(*R) Summary) *Kind {
	k.decode = func(data []byte) (any, error) {
		r := new(R)
		if err := json.Unmarshal(data, r); err != nil {
			return nil, err
		}
		return r, nil
	}
	k.summarize = func(v any) Summary {
		r, ok := v.(*R)
		if !ok || summarize == nil {
			return Summary{}
		}
		return summarize(r)
	}
	return &k
}
