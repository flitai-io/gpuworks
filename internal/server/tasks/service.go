package tasks

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// Lookup resolves the names a page shows, each for the whole page in one
// read; *store.Store satisfies it.
type Lookup interface {
	TaskNodeRefs(ids []uint) (map[uint]taskrow.NodeRef, error)
	TaskNodeIDByUUID(uuid string) (uint, error)
	TaskUsernames(ids []uint) (map[uint]string, error)
}

// OccupantSource lists one kind of what runs on a node.
type OccupantSource interface {
	// OccupantKind is the kind it lists.
	OccupantKind() string
	// Visible says whether the caller may see this kind.
	Visible(c Caller) bool
	NodeOccupants(ctx context.Context, nodeID uint) ([]dto.NodeOccupant, error)
}

// Service is the task center behind the management API.
type Service struct {
	providers []Provider
	occupants []OccupantSource
	lookup    Lookup
	log       *slog.Logger
	now       func() time.Time
}

// New assembles the task center from its providers and occupant sources.
func New(lookup Lookup, providers []Provider, occupants []OccupantSource, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{providers: providers, occupants: occupants, lookup: lookup, log: log, now: time.Now}
}

// ErrInvalid is a query the API refuses: Field names the parameter, Value
// the value.
type ErrInvalid struct{ Field, Value string }

func (e *ErrInvalid) Error() string {
	return "unknown " + e.Field + " filter " + strconv.Quote(e.Value)
}

// ListFilter names the parameter and the value (the API answers 400
// LIST_FILTER_INVALID).
func (e *ErrInvalid) ListFilter() (string, string) { return e.Field, e.Value }

type statusError struct {
	msg                 string
	notFound, forbidden bool
}

func (e *statusError) Error() string   { return e.msg }
func (e *statusError) NotFound() bool  { return e.notFound }
func (e *statusError) Forbidden() bool { return e.forbidden }

// ErrNodeNotFound is a node filter or occupants read of a node that does
// not exist.
var ErrNodeNotFound error = &statusError{msg: "node not found", notFound: true}

// ErrForbidden is a category the caller may not list.
var ErrForbidden error = &statusError{msg: "the category is for administrators", forbidden: true}

var phases = []string{dto.TaskPhasePending, dto.TaskPhaseRunning, dto.TaskPhaseStopping, dto.TaskPhaseEnded}

// List is one page of GET /api/v1/tasks. A provider that fails is named in
// Unavailable and the page carries the others.
func (s *Service) List(ctx context.Context, userID uint, admin bool, req dto.TaskListRequest) (dto.TaskPage, error) {
	caller := Caller{UserID: userID, Admin: admin}
	out := dto.TaskPage{Items: []dto.Task{}, Kinds: []dto.TaskKindInfo{}, Unavailable: []string{}}
	category := req.Category
	if category == "" {
		category = dto.TaskCategorySubmitted
	}
	if category != dto.TaskCategorySubmitted && category != dto.TaskCategorySystem {
		return out, &ErrInvalid{"category", category}
	}
	if category == dto.TaskCategorySystem && !caller.Admin {
		return out, ErrForbidden
	}
	for _, p := range req.Phases {
		if !slices.Contains(phases, p) {
			return out, &ErrInvalid{"phase", p}
		}
	}
	var visible []Provider
	for _, p := range s.providers {
		if p.Category() == category && p.Visible(caller) {
			visible = append(visible, p)
			out.Kinds = append(out.Kinds, dto.TaskKindInfo{Kind: p.Kind(), Label: p.Label()})
		}
	}
	chosen := visible
	if len(req.Kinds) > 0 {
		chosen = nil
		for _, k := range req.Kinds {
			i := slices.IndexFunc(visible, func(p Provider) bool { return p.Kind() == k })
			if i < 0 {
				return out, &ErrInvalid{"kind", k}
			}
			chosen = append(chosen, visible[i])
		}
	}
	if req.Group != "" {
		// A group is a job run's: only kinds with groups have rows in one.
		var grouped []Provider
		for _, p := range chosen {
			if g, ok := p.(GroupedProvider); ok {
				if !g.ValidGroup(req.Group) {
					return out, &ErrInvalid{"group", req.Group}
				}
				grouped = append(grouped, p)
			}
		}
		chosen = grouped
	}
	cursor, err := ParseCursor(req.Cursor)
	if err != nil {
		return out, &ErrInvalid{"cursor", req.Cursor}
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > MaxLimit {
		return out, &ErrInvalid{"limit", strconv.Itoa(req.Limit)}
	}
	since := s.now().Add(-DefaultWindow)
	if req.Since != nil {
		since = *req.Since
	}
	q := Query{Caller: caller, Phases: req.Phases, Text: strings.TrimSpace(req.Query), Group: req.Group, Since: since.UTC(), Cursor: cursor, Limit: limit}
	if req.NodeUUID != "" {
		id, err := s.lookup.TaskNodeIDByUUID(req.NodeUUID)
		if err != nil {
			return out, err
		}
		if id == 0 {
			return out, ErrNodeNotFound
		}
		q.NodeID = id
	}

	var all []Row
	for _, p := range chosen {
		rows, err := p.List(ctx, q)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			s.log.Warn("task center: a kind could not be read", "kind", p.Kind(), "error", err)
			out.Unavailable = append(out.Unavailable, p.Kind())
			continue
		}
		all = append(all, rows...)
	}
	// Newest first; at one time, by kind; within a kind, as its provider
	// ordered them (the stable sort keeps that order).
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].At.Equal(all[j].At) {
			return all[i].At.After(all[j].At)
		}
		return all[i].Task.Kind < all[j].Task.Kind
	})
	if len(all) > limit {
		last := all[limit-1]
		out.Next = Cursor{At: last.At.UTC(), Kind: last.Task.Kind, ID: last.Task.ID}.Encode()
		all = all[:limit]
	}
	if err := s.resolve(all); err != nil {
		return out, err
	}
	for _, r := range all {
		out.Items = append(out.Items, r.Task)
	}
	return out, nil
}

// resolve fills the node, card and creator names of a page, one read each.
func (s *Service) resolve(rows []Row) error {
	var nodeIDs, userIDs []uint
	for _, r := range rows {
		if r.NodeID != 0 {
			nodeIDs = append(nodeIDs, r.NodeID)
		}
		for _, c := range r.Cards {
			nodeIDs = append(nodeIDs, c.NodeID)
		}
		if r.UserID != 0 && r.Task.CreatedBy == nil {
			userIDs = append(userIDs, r.UserID)
		}
	}
	nodes := map[uint]taskrow.NodeRef{}
	if len(nodeIDs) > 0 {
		var err error
		if nodes, err = s.lookup.TaskNodeRefs(dedupe(nodeIDs)); err != nil {
			return err
		}
	}
	users := map[uint]string{}
	if len(userIDs) > 0 {
		var err error
		if users, err = s.lookup.TaskUsernames(dedupe(userIDs)); err != nil {
			return err
		}
	}
	for i := range rows {
		r := &rows[i]
		if n, ok := nodes[r.NodeID]; ok {
			r.Task.NodeUUID, r.Task.NodeName = n.UUID, n.Name
		}
		r.Task.Cards = make([]dto.TaskCard, 0, len(r.Cards))
		for _, c := range r.Cards {
			r.Task.Cards = append(r.Task.Cards, dto.TaskCard{NodeUUID: nodes[c.NodeID].UUID, GPUIndex: c.GPUIndex})
		}
		if r.UserID != 0 && r.Task.CreatedBy == nil {
			if name, ok := users[r.UserID]; ok {
				r.Task.CreatedBy = &dto.TaskUser{ID: r.UserID, Username: name}
			}
		}
		if r.Task.Actions == nil {
			r.Task.Actions = []string{}
		}
	}
	return nil
}

func dedupe(ids []uint) []uint {
	slices.Sort(ids)
	return slices.Compact(ids)
}

// NodeOccupants is what runs on the node now, newest first. A source that
// fails is named in Unavailable.
func (s *Service) NodeOccupants(ctx context.Context, userID uint, admin bool, nodeUUID string) (dto.NodeOccupants, error) {
	caller := Caller{UserID: userID, Admin: admin}
	out := dto.NodeOccupants{Items: []dto.NodeOccupant{}, Unavailable: []string{}}
	id, err := s.lookup.TaskNodeIDByUUID(nodeUUID)
	if err != nil {
		return out, err
	}
	if id == 0 {
		return out, ErrNodeNotFound
	}
	for _, src := range s.occupants {
		if !src.Visible(caller) {
			continue
		}
		items, err := src.NodeOccupants(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			s.log.Warn("node occupants: a kind could not be read", "kind", src.OccupantKind(), "error", err)
			out.Unavailable = append(out.Unavailable, src.OccupantKind())
			continue
		}
		out.Items = append(out.Items, items...)
	}
	for i := range out.Items {
		if out.Items[i].Cards == nil {
			out.Items[i].Cards = []int{}
		}
		if out.Items[i].Ports == nil {
			out.Items[i].Ports = []int{}
		}
	}
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := out.Items[i].StartedAt, out.Items[j].StartedAt
		switch {
		case a == nil && b == nil:
			return out.Items[i].Name < out.Items[j].Name
		case a == nil:
			return true
		case b == nil:
			return false
		}
		return a.After(*b)
	})
	return out, nil
}
