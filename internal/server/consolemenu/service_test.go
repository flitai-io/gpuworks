package consolemenu

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// fakeStore keeps the overrides in memory with the store's revision rule,
// counts reads, and fails on demand.
type fakeStore struct {
	o             menu.Overrides
	revisionReads int
	overrideReads int
	failRevision  error
	failSave      error
	lastKeep      []string
}

func (f *fakeStore) MenuRevision() (int64, error) {
	f.revisionReads++
	return f.o.Revision, f.failRevision
}

func (f *fakeStore) MenuOverrides() (menu.Overrides, error) {
	f.overrideReads++
	return f.o, nil
}

func (f *fakeStore) SaveMenu(_ context.Context, base int64, o menu.Overrides, keep []string, by string) (int64, error) {
	if f.failSave != nil {
		return 0, f.failSave
	}
	if base != f.o.Revision {
		return 0, menu.ErrRevisionConflict
	}
	f.lastKeep = keep
	kept := []menu.ItemOverride{}
	for _, it := range f.o.Items {
		for _, id := range keep {
			if it.ID == id {
				kept = append(kept, it)
			}
		}
	}
	o.Items = append(kept, o.Items...)
	o.Revision, o.UpdatedBy = base+1, by
	f.o = o
	return o.Revision, nil
}

func (f *fakeStore) ResetMenu(_ context.Context, base int64, by string) (int64, error) {
	if base != f.o.Revision {
		return 0, menu.ErrRevisionConflict
	}
	f.o = menu.Overrides{Revision: base + 1, UpdatedBy: by}
	return f.o.Revision, nil
}

func ids(m dto.ConsoleMenu) string {
	var parts []string
	for _, g := range m.Groups {
		for _, it := range g.Items {
			parts = append(parts, it.ID)
		}
	}
	return strings.Join(parts, ",")
}

// everything is a viewer's actions when the viewer may take every one.
func everything(string) bool { return true }

// The effective menu costs one revision read per request; the overrides are
// read again only for a new revision.
func TestEffectiveReadsTheOverridesOncePerRevision(t *testing.T) {
	st := &fakeStore{}
	s := New(st)
	for i := 0; i < 5; i++ {
		if _, err := s.Effective("user", everything, nil, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	if st.revisionReads != 5 || st.overrideReads != 1 {
		t.Fatalf("revision reads %d, override reads %d", st.revisionReads, st.overrideReads)
	}
	st.o = menu.Overrides{Revision: 1, Items: []menu.ItemOverride{{ID: "nodes", Hidden: true}}}
	m, _ := s.Effective("user", everything, nil, true, nil)
	if strings.Contains(ids(m), "nodes") || st.overrideReads != 2 || m.Revision != 1 {
		t.Fatalf("after a save elsewhere: %s reads %d", ids(m), st.overrideReads)
	}
	st.failRevision = errors.New("db down")
	if _, err := s.Effective("user", everything, nil, true, nil); err == nil {
		t.Fatal("a failed revision read must fail the menu")
	}
}

// Contributed entries join the catalog; contributing again replaces them, so
// a router built twice adds nothing twice; a hidden feature hides its entry.
func TestContributeAndFeatureAccess(t *testing.T) {
	s := New(&fakeStore{})
	nav := []dto.NavContribution{{ID: "log", Group: "admin", LabelKey: "audit:nav", Route: "/audit", Feature: "ee.audit"}}
	s.Contribute("audit", nav)
	s.Contribute("audit", nav)
	full := func(string) featuregate.Access { return featuregate.Full }
	m, _ := s.Effective("admin", everything, nil, true, full)
	if got := ids(m); strings.Count(got, "ext:audit:log") != 1 {
		t.Fatalf("menu = %s", got)
	}
	hidden := func(string) featuregate.Access { return featuregate.Hidden }
	if m, _ := s.Effective("admin", everything, nil, true, hidden); strings.Contains(ids(m), "ext:audit") {
		t.Fatalf("hidden feature still shown: %s", ids(m))
	}
	locked := func(string) featuregate.Access { return featuregate.Locked }
	m, _ = s.Effective("admin", everything, nil, true, locked)
	last := m.Groups[len(m.Groups)-1].Items
	if it := last[len(last)-1]; it.ID != "ext:audit:log" || !it.Locked {
		t.Fatalf("locked entry = %+v", it)
	}
}

// A save keeps the dormant overrides of an extension that is away, refuses
// an invalid proposal and a stale revision with their product codes.
func TestSaveKeepsDormantAndMapsRefusals(t *testing.T) {
	st := &fakeStore{o: menu.Overrides{Revision: 4, Items: []menu.ItemOverride{{ID: "ext:gone:x", Hidden: true}}}}
	s := New(st)
	ed, rev, err := s.Save(context.Background(), dto.MenuSave{Revision: 4, Items: []dto.MenuItemChange{{ID: "gpus", Hidden: true}}}, "alice")
	if err != nil || rev != 5 || ed.Revision != 5 || ed.UpdatedBy != "alice" {
		t.Fatalf("save = %+v %d %v", ed.Revision, rev, err)
	}
	if len(st.lastKeep) != 1 || st.lastKeep[0] != "ext:gone:x" {
		t.Fatalf("keep = %v", st.lastKeep)
	}
	var perr *messages.ProductError
	if _, _, err := s.Save(context.Background(), dto.MenuSave{Revision: 5, Items: []dto.MenuItemChange{{ID: "settings", Hidden: true}}}, "alice"); !errors.As(err, &perr) || perr.Code() != messages.ErrorMenuSettingsRequired {
		t.Fatalf("invalid save err = %v", err)
	}
	_, _, err = s.Save(context.Background(), dto.MenuSave{Revision: 1}, "bob")
	if !errors.As(err, &perr) || perr.Code() != messages.ErrorMenuRevisionConflict || perr.Params()["revision"] != int64(5) {
		t.Fatalf("stale save err = %v", err)
	}
	st.failSave = errors.New("disk full")
	if _, _, err := s.Save(context.Background(), dto.MenuSave{Revision: 5}, "bob"); err == nil || errors.As(err, &perr) {
		t.Fatalf("a store failure stays a plain error: %v", err)
	}
	if _, _, err := s.Reset(context.Background(), 2, "bob"); !errors.As(err, &perr) || perr.Code() != messages.ErrorMenuRevisionConflict {
		t.Fatalf("stale reset err = %v", err)
	}
	if _, rev, err := s.Reset(context.Background(), 5, "bob"); err != nil || rev != 6 {
		t.Fatalf("reset = %d %v", rev, err)
	}
	if _, err := s.Preview(dto.MenuSave{Items: []dto.MenuItemChange{{ID: "nope"}}}, nil); !errors.As(err, &perr) || perr.Code() != messages.ErrorMenuEntryUnknown {
		t.Fatalf("invalid preview err = %v", err)
	}
}
