// Package tasks is the task center's read model (ADR 0149): one list of the
// work users submitted (app job runs, batches, benchmark runs) and of the
// operations the platform runs (model downloads and syncs, image pulls and
// transfers, agent upgrades, network tests), and what runs on a node.
//
// It owns no row. Each kind is a Provider that reads its owner's own rows
// through its owner's package and words them as dto.Task: which phase an
// owner's state is, what it is called, which actions it offers now are the
// owner's rules, written beside them. The Service asks every provider the
// caller may see for one bounded, index-backed page and merges the pages by
// time; it resolves node and user names for the whole page in one read
// each. It depends on the API's wire types and the leaf taskrow only.
package tasks

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// DefaultWindow is how far back ended tasks are listed when the caller
// names no since.
const DefaultWindow = 7 * 24 * time.Hour

// MaxLimit is the largest page.
const MaxLimit = 100

// Caller is who asks: an administrator sees every kind and every row; a
// user sees the submitted kinds whose owners let users see rows, and only
// the rows the owner lets them see.
type Caller struct {
	UserID uint
	Admin  bool
}

// Card is a card a task holds or held, by node row ID.
type Card struct {
	NodeID   uint
	GPUIndex int
}

// Row is one provider's task: the wire row without the names the Service
// resolves for the whole page (node, cards' nodes, creator), and the time
// it is ordered by.
type Row struct {
	Task dto.Task
	// At orders the list, newest first: when the task was created, or for
	// a kind without a creation record its last activity.
	At     time.Time
	NodeID uint
	Cards  []Card
	// UserID is who created it, 0 when the owner records nobody.
	UserID uint
}

// Query is one page's read, as each provider gets it.
type Query struct {
	Caller Caller
	Phases []string
	NodeID uint
	Text   string
	// Group is a run group name; only GroupedProviders list rows for it.
	Group  string
	Since  time.Time
	Cursor *Cursor
	Limit  int
}

// Window is the query as an owner's store method takes it, for kind with
// the owner's states in progress (active) and ended (ended), phaseOf naming
// each state's phase: the states the phase filter keeps, the cursor as it
// cuts this kind's rows, and limit+1 rows so the merge knows whether more
// follow.
func (q Query) Window(kind string, active, ended []string, phaseOf func(state string) string) taskrow.Window {
	keep := func(states []string) []string {
		if len(q.Phases) == 0 {
			return states
		}
		var out []string
		for _, s := range states {
			for _, p := range q.Phases {
				if phaseOf(s) == p {
					out = append(out, s)
					break
				}
			}
		}
		return out
	}
	w := taskrow.Window{ActiveStates: keep(active), EndedStates: keep(ended), Since: q.Since, NodeID: q.NodeID, Text: q.Text, Group: q.Group, Limit: q.Limit + 1}
	if !q.Caller.Admin {
		w.UserID = q.Caller.UserID
	}
	if c := q.Cursor; c != nil {
		w.At, w.ID = c.At, c.ID
		switch {
		case kind == c.Kind:
			w.Mode = taskrow.BoundTuple
		case kind > c.Kind:
			// At the cursor's time this kind sorts after the cursor's.
			w.Mode = taskrow.BoundAtOrBefore
		default:
			w.Mode = taskrow.BoundBefore
		}
	}
	return w
}

// Provider is one kind of the task center.
type Provider interface {
	// Kind is the kind's stable name (app_job_run, batch, ...).
	Kind() string
	// Label is the kind's name in both console languages.
	Label() dto.LabelText
	// Category is dto.TaskCategorySubmitted or dto.TaskCategorySystem.
	Category() string
	// Visible says whether the caller may see this kind at all.
	Visible(c Caller) bool
	// List is the kind's page for q: at most q.Limit+1 rows ordered by At
	// newest first and then by the kind's ID descending, all after the
	// cursor, only the rows the caller may see.
	List(ctx context.Context, q Query) ([]Row, error)
}

// GroupedProvider is a kind whose rows belong to run groups (job runs): a
// list for a group reads only such kinds, and ValidGroup says whether a
// name can be a group at all.
type GroupedProvider interface {
	Provider
	ValidGroup(name string) bool
}

// Cursor is where the next page starts: after the row at At of Kind with
// ID.
type Cursor struct {
	At   time.Time `json:"t"`
	Kind string    `json:"k"`
	ID   string    `json:"i"`
}

// ErrBadCursor is a cursor this server did not issue.
var ErrBadCursor = errors.New("invalid cursor")

// Encode is the cursor as the API sends it.
func (c Cursor) Encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// ParseCursor reads a cursor the API sent.
func ParseCursor(s string) (*Cursor, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c Cursor
	if err := json.Unmarshal(raw, &c); err != nil || c.Kind == "" || c.At.IsZero() {
		return nil, ErrBadCursor
	}
	return &c, nil
}

// Label is a label in both console languages.
func Label(en, zh string) dto.LabelText { return dto.LabelText{EN: en, ZH: zh} }

// Ended marks t as ended with outcome at end.
func Ended(t *dto.Task, outcome string, end *time.Time) {
	t.Phase = dto.TaskPhaseEnded
	o := outcome
	t.Outcome = &o
	if end != nil {
		e := end.UTC()
		t.EndedAt = &e
	}
}

// UTC copies a time pointer in UTC.
func UTC(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	t := p.UTC()
	return &t
}

// AfterCursor says whether a row at at with ID id comes after the window's
// cursor, for an owner that reads its few rows whole and cuts them in
// memory; numeric compares IDs as numbers.
func AfterCursor(w taskrow.Window, at time.Time, id string, numeric bool) bool {
	switch w.Mode {
	case taskrow.BoundBefore:
		return at.Before(w.At)
	case taskrow.BoundAtOrBefore:
		return !at.After(w.At)
	case taskrow.BoundTuple:
		if !at.Equal(w.At) {
			return at.Before(w.At)
		}
		if numeric {
			a, _ := strconv.ParseUint(id, 10, 64)
			b, _ := strconv.ParseUint(w.ID, 10, 64)
			return a < b
		}
		return id < w.ID
	}
	return true
}
