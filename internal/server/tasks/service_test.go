package tasks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// fakeRow is one row a fake owner keeps.
type fakeRow struct {
	id     string
	state  string
	at     time.Time
	node   uint
	user   uint
	title  string
	cards  []Card
	userID uint
}

var fakeStates = StateWords{
	"queued":  Word(dto.TaskPhasePending, "", "Queued", "排队中"),
	"running": Word(dto.TaskPhaseRunning, "", "Running", "运行中"),
	"done":    Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Done", "已完成"),
	"failed":  Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
}

// fakeProvider is an owner that applies the window to its rows the way the
// store does: the active half at any age, the ended half since Since, both
// cut by the cursor, the user's rows only for a user, newest first.
type fakeProvider struct {
	kind     string
	category string
	admin    bool
	numeric  bool
	rows     []fakeRow
	err      error
	windows  []taskrow.Window
}

func (p *fakeProvider) Kind() string         { return p.kind }
func (p *fakeProvider) Label() dto.LabelText { return Label(p.kind, p.kind) }
func (p *fakeProvider) Category() string {
	if p.category == "" {
		return dto.TaskCategorySubmitted
	}
	return p.category
}
func (p *fakeProvider) Visible(c Caller) bool { return !p.admin || c.Admin }
func (p *fakeProvider) List(_ context.Context, q Query) ([]Row, error) {
	if p.err != nil {
		return nil, p.err
	}
	active, ended := fakeStates.Split()
	w := q.Window(p.kind, active, ended, fakeStates.PhaseOf)
	p.windows = append(p.windows, w)
	var out []Row
	for _, r := range p.rows {
		isEnded := fakeStates.PhaseOf(r.state) == dto.TaskPhaseEnded
		switch {
		case isEnded && (!slices.Contains(w.EndedStates, r.state) || r.at.Before(w.Since)):
			continue
		case !isEnded && !slices.Contains(w.ActiveStates, r.state):
			continue
		case w.NodeID != 0 && r.node != w.NodeID:
			continue
		case w.UserID != 0 && r.user != w.UserID:
			continue
		case !AfterCursor(w, r.at, r.id, p.numeric):
			continue
		}
		t := dto.Task{Kind: p.kind, KindLabel: p.Label(), ID: r.id, Title: r.title, CreatedAt: r.at}
		fakeStates.Apply(&t, r.state, nil)
		out = append(out, Row{Task: t, At: r.at, NodeID: r.node, Cards: r.cards, UserID: r.userID})
	}
	return SortRows(out, q.Limit, p.numeric), nil
}

type fakeLookup struct {
	nodes map[uint]taskrow.NodeRef
	users map[uint]string
	calls int
}

func (l *fakeLookup) TaskNodeRefs(ids []uint) (map[uint]taskrow.NodeRef, error) {
	l.calls++
	out := map[uint]taskrow.NodeRef{}
	for _, id := range ids {
		if n, ok := l.nodes[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func (l *fakeLookup) TaskNodeIDByUUID(uuid string) (uint, error) {
	for id, n := range l.nodes {
		if n.UUID == uuid {
			return id, nil
		}
	}
	return 0, nil
}

func (l *fakeLookup) TaskUsernames(ids []uint) (map[uint]string, error) {
	l.calls++
	out := map[uint]string{}
	for _, id := range ids {
		if n, ok := l.users[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

var t0 = time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)

func newTestService(providers ...Provider) (*Service, *fakeLookup) {
	l := &fakeLookup{nodes: map[uint]taskrow.NodeRef{1: {UUID: "n-1", Name: "gpu-a"}, 2: {UUID: "n-2", Name: "gpu-b"}}, users: map[uint]string{7: "alice"}}
	s := New(l, providers, nil, nil)
	s.now = func() time.Time { return t0.Add(time.Hour) }
	return s, l
}

func ids(items []dto.Task) []string {
	out := make([]string, len(items))
	for i, t := range items {
		out[i] = t.Kind + ":" + t.ID
	}
	return out
}

// Paging through every page lists each row once, in time order, kinds at
// one time in kind order, within a kind by ID descending: equal times
// across kinds and within a kind included.
func TestListPagesEveryRowOnceInOrder(t *testing.T) {
	a := &fakeProvider{kind: "a_kind", rows: []fakeRow{
		{id: "a3", state: "running", at: t0},
		{id: "a2", state: "done", at: t0},
		{id: "a1", state: "failed", at: t0.Add(-time.Minute)},
	}}
	b := &fakeProvider{kind: "b_kind", numeric: true, rows: []fakeRow{
		{id: "10", state: "queued", at: t0},
		{id: "9", state: "done", at: t0.Add(-time.Minute)},
		{id: "8", state: "done", at: t0.Add(-2 * time.Minute)},
	}}
	s, _ := newTestService(a, b)
	var got []string
	cursor := ""
	for page := 0; page < 10; page++ {
		out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Items) > 2 {
			t.Fatalf("page %d has %d items", page, len(out.Items))
		}
		got = append(got, ids(out.Items)...)
		if out.Next == "" {
			break
		}
		cursor = out.Next
	}
	want := []string{"a_kind:a3", "a_kind:a2", "b_kind:10", "a_kind:a1", "b_kind:9", "b_kind:8"}
	if !slices.Equal(got, want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
}

func TestListLastPageHasNoNext(t *testing.T) {
	a := &fakeProvider{kind: "a_kind", rows: []fakeRow{{id: "a1", state: "running", at: t0}, {id: "a2", state: "running", at: t0.Add(time.Second)}}}
	s, _ := newTestService(a)
	out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 2 || out.Next != "" {
		t.Fatalf("items %v next %q, want both rows and no next", ids(out.Items), out.Next)
	}
}

// Ended tasks older than the window are left out; a task still in
// progress is listed however old.
func TestListWindowKeepsOldTasksInProgress(t *testing.T) {
	a := &fakeProvider{kind: "a_kind", rows: []fakeRow{
		{id: "old-running", state: "running", at: t0.Add(-30 * 24 * time.Hour)},
		{id: "old-done", state: "done", at: t0.Add(-8 * 24 * time.Hour)},
		{id: "new-done", state: "done", at: t0},
	}}
	s, _ := newTestService(a)
	out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(out.Items); !slices.Equal(got, []string{"a_kind:new-done", "a_kind:old-running"}) {
		t.Fatalf("items = %v", got)
	}
	since := t0.Add(-10 * 24 * time.Hour)
	out, err = s.List(context.Background(), 1, true, dto.TaskListRequest{Since: &since})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 3 {
		t.Fatalf("since 10 days: items = %v", ids(out.Items))
	}
}

func TestListPhaseFilterAsksOnlyTheMatchingHalf(t *testing.T) {
	a := &fakeProvider{kind: "a_kind", rows: []fakeRow{{id: "r", state: "running", at: t0}, {id: "d", state: "done", at: t0}, {id: "q", state: "queued", at: t0}}}
	s, _ := newTestService(a)
	out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{Phases: []string{dto.TaskPhaseEnded}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(out.Items); !slices.Equal(got, []string{"a_kind:d"}) {
		t.Fatalf("ended = %v", got)
	}
	if w := a.windows[len(a.windows)-1]; len(w.ActiveStates) != 0 || !slices.Equal(w.EndedStates, []string{"done", "failed"}) {
		t.Fatalf("window = %+v", w)
	}
	out, err = s.List(context.Background(), 1, true, dto.TaskListRequest{Phases: []string{dto.TaskPhasePending, dto.TaskPhaseRunning}})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(out.Items); !slices.Equal(got, []string{"a_kind:r", "a_kind:q"}) && !slices.Equal(got, []string{"a_kind:q", "a_kind:r"}) {
		t.Fatalf("active = %v", got)
	}
}

// A user sees the kinds their owners show them, only their own rows of a
// kind with users, and not the platform's operations.
func TestListVisibility(t *testing.T) {
	jobs := &fakeProvider{kind: "app_job_run", admin: true, rows: []fakeRow{{id: "j", state: "running", at: t0}}}
	batches := &fakeProvider{kind: "batch", rows: []fakeRow{{id: "mine", state: "running", at: t0, user: 7, userID: 7}, {id: "theirs", state: "running", at: t0, user: 8, userID: 8}}}
	ops := &fakeProvider{kind: "image_transfer", category: dto.TaskCategorySystem, admin: true, rows: []fakeRow{{id: "1", state: "running", at: t0}}}
	s, _ := newTestService(jobs, batches, ops)

	out, err := s.List(context.Background(), 7, false, dto.TaskListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(out.Items); !slices.Equal(got, []string{"batch:mine"}) {
		t.Fatalf("user items = %v", got)
	}
	if len(out.Kinds) != 1 || out.Kinds[0].Kind != "batch" {
		t.Fatalf("user kinds = %+v", out.Kinds)
	}
	if out.Items[0].CreatedBy == nil || out.Items[0].CreatedBy.Username != "alice" {
		t.Fatalf("created_by = %+v", out.Items[0].CreatedBy)
	}
	if _, err := s.List(context.Background(), 7, false, dto.TaskListRequest{Kinds: []string{"app_job_run"}}); !isInvalid(err, "kind") {
		t.Fatalf("user asking for job runs: %v", err)
	}
	if _, err := s.List(context.Background(), 7, false, dto.TaskListRequest{Category: dto.TaskCategorySystem}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("user asking for system: %v", err)
	}

	out, err = s.List(context.Background(), 1, true, dto.TaskListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 3 || len(out.Kinds) != 2 {
		t.Fatalf("admin submitted: items %v kinds %+v", ids(out.Items), out.Kinds)
	}
	out, err = s.List(context.Background(), 1, true, dto.TaskListRequest{Category: dto.TaskCategorySystem})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(out.Items); !slices.Equal(got, []string{"image_transfer:1"}) {
		t.Fatalf("admin system = %v", got)
	}
}

func isInvalid(err error, field string) bool {
	var inv *ErrInvalid
	return errors.As(err, &inv) && inv.Field == field
}

func TestListRefusesUnknownFilters(t *testing.T) {
	s, _ := newTestService(&fakeProvider{kind: "a_kind"})
	for _, tc := range []struct {
		req   dto.TaskListRequest
		field string
	}{
		{dto.TaskListRequest{Category: "everything"}, "category"},
		{dto.TaskListRequest{Phases: []string{"done"}}, "phase"},
		{dto.TaskListRequest{Kinds: []string{"nope"}}, "kind"},
		{dto.TaskListRequest{Cursor: "not-a-cursor"}, "cursor"},
		{dto.TaskListRequest{Limit: MaxLimit + 1}, "limit"},
	} {
		if _, err := s.List(context.Background(), 1, true, tc.req); !isInvalid(err, tc.field) {
			t.Errorf("%+v: err = %v, want invalid %s", tc.req, err, tc.field)
		}
	}
	if _, err := s.List(context.Background(), 1, true, dto.TaskListRequest{NodeUUID: "missing"}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
}

// A kind that fails is named in unavailable; the page carries the others.
func TestListNamesTheKindsItCouldNotRead(t *testing.T) {
	ok := &fakeProvider{kind: "a_kind", rows: []fakeRow{{id: "x", state: "running", at: t0}}}
	broken := &fakeProvider{kind: "b_kind", err: fmt.Errorf("disk on fire")}
	s, _ := newTestService(ok, broken)
	out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || !slices.Equal(out.Unavailable, []string{"b_kind"}) {
		t.Fatalf("items %v unavailable %v", ids(out.Items), out.Unavailable)
	}
}

// Node and user names are read once per page, whatever the page holds.
func TestListResolvesNamesOncePerPage(t *testing.T) {
	var rows []fakeRow
	for i := 0; i < 20; i++ {
		rows = append(rows, fakeRow{id: strconv.Itoa(100 + i), state: "running", at: t0.Add(time.Duration(i) * time.Second), node: 1 + uint(i%2), userID: 7,
			cards: []Card{{NodeID: 1, GPUIndex: i % 4}, {NodeID: 2, GPUIndex: 0}}})
	}
	p := &fakeProvider{kind: "a_kind", numeric: true, rows: rows}
	s, l := newTestService(p)
	out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if l.calls != 2 {
		t.Fatalf("lookups = %d, want one for nodes and one for users", l.calls)
	}
	first := out.Items[0]
	if first.NodeUUID == "" || first.NodeName == "" || len(first.Cards) != 2 || first.Cards[1].NodeUUID != "n-2" || first.CreatedBy == nil {
		t.Fatalf("resolved row = %+v", first)
	}
	if first.Actions == nil {
		t.Fatal("actions must encode as []")
	}
}

func TestNodeFilterResolvesTheUUID(t *testing.T) {
	p := &fakeProvider{kind: "a_kind", rows: []fakeRow{{id: "on-a", state: "running", at: t0, node: 1}, {id: "on-b", state: "running", at: t0, node: 2}}}
	s, _ := newTestService(p)
	out, err := s.List(context.Background(), 1, true, dto.TaskListRequest{NodeUUID: "n-2"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(out.Items); !slices.Equal(got, []string{"a_kind:on-b"}) {
		t.Fatalf("node filter = %v", got)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	c := Cursor{At: t0, Kind: "batch", ID: "batch_1"}
	got, err := ParseCursor(c.Encode())
	if err != nil || got == nil || !got.At.Equal(c.At) || got.Kind != c.Kind || got.ID != c.ID {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	if got, err := ParseCursor(""); got != nil || err != nil {
		t.Fatalf("empty cursor = %+v, %v", got, err)
	}
	for _, bad := range []string{"!!!", "e30", "eyJrIjoiIn0"} {
		if _, err := ParseCursor(bad); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

type fakeOccupants struct {
	kind  string
	admin bool
	items []dto.NodeOccupant
	err   error
}

func (o fakeOccupants) OccupantKind() string  { return o.kind }
func (o fakeOccupants) Visible(c Caller) bool { return !o.admin || c.Admin }
func (o fakeOccupants) NodeOccupants(context.Context, uint) ([]dto.NodeOccupant, error) {
	return o.items, o.err
}

func TestNodeOccupants(t *testing.T) {
	early, late := t0, t0.Add(time.Minute)
	inference := fakeOccupants{kind: "inference_instance", items: []dto.NodeOccupant{{Kind: "inference_instance", ID: "i1", Name: "qwen", Cards: []int{0}, StartedAt: &early}}}
	apps := fakeOccupants{kind: "app_instance", admin: true, items: []dto.NodeOccupant{{Kind: "app_instance", ID: "a1", Name: "hello", Ports: []int{28200}, StartedAt: &late}}}
	broken := fakeOccupants{kind: "app_job_run", admin: true, err: errors.New("boom")}
	l := &fakeLookup{nodes: map[uint]taskrow.NodeRef{1: {UUID: "n-1"}}}
	s := New(l, nil, []OccupantSource{inference, apps, broken}, nil)

	out, err := s.NodeOccupants(context.Background(), 1, true, "n-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 2 || out.Items[0].ID != "a1" || !slices.Equal(out.Unavailable, []string{"app_job_run"}) {
		t.Fatalf("admin occupants = %+v", out)
	}
	if out.Items[0].Cards == nil || out.Items[1].Ports == nil {
		t.Fatal("cards and ports must encode as []")
	}
	out, err = s.NodeOccupants(context.Background(), 7, false, "n-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].Kind != "inference_instance" || len(out.Unavailable) != 0 {
		t.Fatalf("user occupants = %+v", out)
	}
	if _, err := s.NodeOccupants(context.Background(), 1, true, "n-404"); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
}

// groupedProvider is a fake kind whose rows belong to run groups.
type groupedProvider struct{ *fakeProvider }

func (groupedProvider) ValidGroup(name string) bool { return name == "suite-1" || name == "other" }

// A list for a run group reads only the kinds with groups, hands them the
// group, and refuses a name such a kind says is no group.
func TestListForAGroupReadsOnlyGroupedKinds(t *testing.T) {
	plain := &fakeProvider{kind: "batch", rows: []fakeRow{{id: "b1", state: "running", at: t0}}}
	runs := groupedProvider{&fakeProvider{kind: "app_job_run", rows: []fakeRow{{id: "r1", state: "running", at: t0}}}}
	s, _ := newTestService(plain, runs)
	page, err := s.List(context.Background(), 1, true, dto.TaskListRequest{Group: "suite-1"})
	if err != nil || !slices.Equal(ids(page.Items), []string{"app_job_run:r1"}) {
		t.Fatalf("page = %v %v", ids(page.Items), err)
	}
	if len(plain.windows) != 0 || len(runs.windows) != 1 || runs.windows[0].Group != "suite-1" {
		t.Fatalf("windows: plain %d, runs %+v", len(plain.windows), runs.windows)
	}
	if _, err := s.List(context.Background(), 1, true, dto.TaskListRequest{Group: "Bad name"}); !isInvalid(err, "group") {
		t.Fatalf("a bad group: %v", err)
	}
	// Only kinds without groups chosen: nothing to list.
	page, err = s.List(context.Background(), 1, true, dto.TaskListRequest{Group: "suite-1", Kinds: []string{"batch"}})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("a group of plain kinds = %v %v", ids(page.Items), err)
	}
}
