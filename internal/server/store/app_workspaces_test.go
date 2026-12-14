package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// newWorkspace is a workspace of inst on node asking for cards, with an
// ssh and a web port.
func newWorkspace(id, name string, inst approw.Instance, node uint, cards approw.WorkspaceCards) approw.NewWorkspace {
	return approw.NewWorkspace{
		Workspace: approw.Workspace{
			ID: id, InstanceID: inst.ID, App: inst.App, Name: name, NodeID: node, Image: "example/dev:1",
			Command: []string{"/bin/sh"}, Args: []string{"-c", "sleep infinity"},
			Env:    []approw.WorkspaceEnv{{Name: "A", Value: "1"}},
			Labels: []approw.WorkspaceLabel{{Key: "team", Value: "ml"}},
			Mounts: []approw.WorkspaceMount{{Kind: approw.MountData, SourcePath: "home", Target: "/home/dev"}},
			Ports:  []approw.WorkspacePort{{Name: "ssh", Port: 22, Protocol: approw.PortTCP}, {Name: "web", Port: 8888, Protocol: approw.PortHTTP}},
			Cards:  cards, CreatedBy: 1,
		},
		PortStart: 28200, PortEnd: 28999,
	}
}

func cardsOf(w approw.Workspace) []int {
	out := []int{}
	for _, c := range w.Held {
		out = append(out, c.Index)
	}
	return out
}

func waitUntil() *time.Time {
	at := time.Now().Add(time.Hour)
	return &at
}

// A workspace holds its cards through the claim table: a job run and an
// instance cannot take them, the node's cards name the workspace as the
// holder, the ledger's read sees it; a stop releases them (a job run takes
// one) and keeps them as the cards the container is bound to; a start that
// finds them taken is refused, a start with no card succeeds and is a
// rebind.
func TestWorkspaceHoldsReleasesAndReclaimsCards(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000001", "dev", inst, a.ID, approw.WorkspaceCards{Rule: approw.CardRuleCount, RuleCount: 2}))
	if err != nil {
		t.Fatal(err)
	}
	if w.State != proto.WorkspacePending || w.Desired != proto.WorkspaceDesiredRunning || w.Generation != 1 || w.Binding != 1 ||
		!slices.Equal(cardsOf(w), []int{0, 1}) || !slices.Equal(w.LastCards, []int{0, 1}) || len(w.Ports) != 2 ||
		w.Ports[0].HostPort == 0 || w.Ports[0].HostPort == w.Ports[1].HostPort || strings.Join(w.Args, " ") != "-c sleep infinity" ||
		len(w.Env) != 1 || len(w.Labels) != 1 || len(w.Mounts) != 1 || w.CreatedVia != approw.CreatedViaApp {
		t.Fatalf("created = %+v", w)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000a0001", inst, a.ID, 0)); claimReason(err) != approw.CardBusyWorkspace {
		t.Fatalf("job run on a workspace's card: %v", err)
	}
	held, err := st.JobRunCardsForNode(a.ID)
	if err != nil || held[0] != (CardHolder{Kind: CardHolderWorkspace, ID: w.ID}) || len(held) != 2 {
		t.Fatalf("held = %v %v", held, err)
	}
	if err := refuseJobRunCards(st.db, a.ID, "[1]"); !errors.Is(err, ErrCardHeldByJobRun) {
		t.Fatalf("an instance on a workspace's card: %v", err)
	}

	w, err = st.StopAppWorkspace(w.ID, "", "")
	if err != nil || w.State != proto.WorkspaceStopping || w.Desired != proto.WorkspaceDesiredStopped || len(w.Held) != 0 ||
		!slices.Equal(w.LastCards, []int{0, 1}) {
		t.Fatalf("stopped = %+v %v", w, err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000a0002", inst, a.ID, 0)); err != nil {
		t.Fatalf("a job run on a stopped workspace's card: %v", err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1)
	if _, err := st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID, Cards: approw.WorkspaceCards{Indexes: []int{0, 1}}}); claimReason(err) != approw.CardBusyJob {
		t.Fatalf("start on a taken card: %v", err)
	}
	w, err = st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID})
	if err != nil || w.State != proto.WorkspacePending || len(w.Held) != 0 || w.Binding != 2 || len(w.LastCards) != 0 {
		t.Fatalf("started without cards = %+v %v", w, err)
	}
	if _, err := st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID}); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("start of a started workspace: %v", err)
	}
}

// report applies one node report.
func report(t *testing.T, st *Store, node uint, id, state string, generation, binding int64) {
	t.Helper()
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: node, ID: id, State: state, Generation: generation, Binding: binding,
		Container: state != proto.WorkspaceFailed}}); err != nil {
		t.Fatal(err)
	}
}

// A count rule prefers the cards the container is bound to: a stop and a
// start keep them (no rebind); when one is taken, others are picked and
// the binding moves on.
func TestWorkspaceStartPrefersItsBoundCards(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	two := approw.WorkspaceCards{Rule: approw.CardRuleCount, RuleCount: 2}
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000b0001", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000002", "dev", inst, a.ID, two))
	if err != nil || !slices.Equal(cardsOf(w), []int{1, 2}) {
		t.Fatalf("created = %+v %v", w, err)
	}
	if _, err := st.EndAppJobRun("jobrun-0000000b0001", proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1)
	w, err = st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID, Cards: two})
	if err != nil || !slices.Equal(cardsOf(w), []int{1, 2}) || w.Binding != 1 {
		t.Fatalf("restarted = %+v %v, want its cards 1 and 2 again", w, err)
	}
	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1)
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000b0002", inst, a.ID, 2)); err != nil {
		t.Fatal(err)
	}
	w, err = st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID, Cards: two})
	if err != nil || !slices.Equal(cardsOf(w), []int{0, 1}) || w.Binding != 2 || !slices.Equal(w.LastCards, []int{0, 1}) {
		t.Fatalf("restarted = %+v %v, want cards 0 and 1, rebound", w, err)
	}
}

// Workspaces and job runs wait in one queue per card: a workspace waiting
// for a card makes it busy (queued) to a later job run, a job run waiting
// for a card makes it busy to a later workspace start, and the earlier one
// claims first.
func TestWorkspacesAndJobRunsQueueTogether(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0001", inst, a.ID, 0)); err != nil {
		t.Fatal(err)
	}
	ws := newWorkspace("ws-000000000003", "dev", inst, a.ID, approw.WorkspaceCards{Indexes: []int{0}})
	ws.WaitDeadline = waitUntil()
	w, err := st.CreateAppWorkspace(ws)
	if err != nil || w.State != proto.WorkspaceWaiting || len(w.Held) != 0 || !slices.Equal(w.Cards.Indexes, []int{0}) || w.WaitSince == nil {
		t.Fatalf("waiting = %+v %v", w, err)
	}
	if _, err := st.EndAppJobRun("jobrun-0000000c0001", proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0002", inst, a.ID, 0)); claimReason(err) != approw.CardBusyQueued {
		t.Fatalf("a job run behind a waiting workspace: %v", err)
	}
	if err := st.AppWorkspaceWaitBlocker(approw.WorkspaceStart{ID: w.ID, Cards: w.Cards}, *w.WaitSince); err != nil {
		t.Fatalf("blocker = %v, want none", err)
	}
	waiting, err := st.WaitingAppWorkspaces(10)
	if err != nil || len(waiting) != 1 || waiting[0].ID != w.ID {
		t.Fatalf("waiting = %+v %v", waiting, err)
	}
	w, err = st.ClaimWaitingAppWorkspace(approw.WorkspaceStart{ID: w.ID, Cards: w.Cards})
	if err != nil || w.State != proto.WorkspacePending || !slices.Equal(cardsOf(w), []int{0}) || w.WaitSince != nil {
		t.Fatalf("claimed = %+v %v", w, err)
	}
	if _, err := st.ClaimWaitingAppWorkspace(approw.WorkspaceStart{ID: w.ID}); !errors.Is(err, approw.ErrNotWaiting) {
		t.Fatalf("claim of a workspace that no longer waits: %v", err)
	}

	// The other way: a job run waits for card 1, a workspace's start comes
	// after it and finds card 1 queued.
	if _, err := st.CreateAppJobRun(newRun("jobrun-0000000c0003", inst, a.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAppJobRun(waitRun("jobrun-0000000c0004", inst, a.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EndAppJobRun("jobrun-0000000c0003", proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	other := newWorkspace("ws-000000000004", "other", inst, a.ID, approw.WorkspaceCards{Indexes: []int{1}})
	other.Ports = nil
	if _, err := st.CreateAppWorkspace(other); claimReason(err) != approw.CardBusyQueued {
		t.Fatalf("a workspace behind a waiting job run: %v", err)
	}
	// A rule waits for every card of the node: nothing else is free to a
	// later claim while it waits.
	rule := newWorkspace("ws-000000000005", "rule", inst, a.ID, approw.WorkspaceCards{Rule: approw.CardRuleCount, RuleCount: 4})
	rule.Ports, rule.WaitDeadline = nil, waitUntil()
	if w, err := st.CreateAppWorkspace(rule); err != nil || w.State != proto.WorkspaceWaiting {
		t.Fatalf("rule wait = %+v %v", w, err)
	}
	cards, err := st.AppJobNodeCards(a.ID)
	if err != nil || cards[3].Busy != approw.CardBusyQueued {
		t.Fatalf("node cards = %+v %v", cards, err)
	}
	w, err = st.SetAppWorkspaceState("ws-000000000005", proto.WorkspaceStopped, proto.ErrorWorkspaceWaitTimeout, "waited")
	if err != nil || w.State != proto.WorkspaceStopped || w.Desired != proto.WorkspaceDesiredStopped || w.Code != proto.ErrorWorkspaceWaitTimeout || w.WaitSince != nil {
		t.Fatalf("timed out = %+v %v", w, err)
	}
}

// The caps and the refusals of a creation: a taken name, the instance's
// workspaces, its held cards, the node's host ports; a refusal stores
// nothing.
func TestWorkspaceCreationCaps(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	none := approw.WorkspaceCards{}
	in := newWorkspace("ws-000000000010", "dev", inst, a.ID, approw.WorkspaceCards{Indexes: []int{0, 1}})
	in.MaxPerInstance, in.MaxCardsPerInstance = 2, 3
	if _, err := st.CreateAppWorkspace(in); err != nil {
		t.Fatal(err)
	}
	dup := newWorkspace("ws-000000000011", "dev", inst, a.ID, none)
	if _, err := st.CreateAppWorkspace(dup); !errors.Is(err, approw.ErrWorkspaceNameTaken) {
		t.Fatalf("taken name: %v", err)
	}
	many := newWorkspace("ws-000000000012", "more", inst, a.ID, approw.WorkspaceCards{Indexes: []int{2, 3}})
	many.MaxCardsPerInstance = 3
	if _, err := st.CreateAppWorkspace(many); !errors.Is(err, approw.ErrWorkspaceCardLimit) {
		t.Fatalf("card cap: %v", err)
	}
	ports := newWorkspace("ws-000000000013", "ports", inst, a.ID, none)
	ports.PortStart, ports.PortEnd = 28200, 28201
	if _, err := st.CreateAppWorkspace(ports); !errors.Is(err, approw.ErrWorkspacePortsExhausted) {
		t.Fatalf("ports: %v", err)
	}
	if _, err := st.CreateAppWorkspace(newWorkspace("ws-000000000014", "third", inst, a.ID, none)); err != nil {
		t.Fatal(err)
	}
	capped := newWorkspace("ws-000000000015", "fourth", inst, a.ID, none)
	capped.MaxPerInstance = 2
	if _, err := st.CreateAppWorkspace(capped); !errors.Is(err, approw.ErrWorkspaceLimit) {
		t.Fatalf("workspace cap: %v", err)
	}
	gone := newWorkspace("ws-000000000016", "x", approw.Instance{ID: "app-00000000dead", App: "burn"}, a.ID, none)
	if _, err := st.CreateAppWorkspace(gone); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("no instance: %v", err)
	}
	list, err := st.AppWorkspacesForInstance(inst.ID)
	if err != nil || len(list) != 2 || list[0].ID != "ws-000000000010" || list[1].ID != "ws-000000000014" {
		t.Fatalf("list = %+v %v", list, err)
	}
	if n, err := st.AppWorkspaceCountForNode(a.ID); err != nil || n != 2 {
		t.Fatalf("node count = %d %v", n, err)
	}
}

// Host ports stay clear of the node's instance ports and runs' ports, and
// instances and runs stay clear of them; entry ports are one pool for
// instances and workspace ports; a stop gives a workspace's entry port
// back.
func TestWorkspacePortsShareTheNodesAndThePool(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	if err := st.db.Model(&AppInstance{}).Where("id = ?", inst.ID).Updates(map[string]any{"web_port": 28200, "gateway_port": 28201}).Error; err != nil {
		t.Fatal(err)
	}
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000020", "dev", inst, a.ID, approw.WorkspaceCards{}))
	if err != nil || w.Ports[0].HostPort != 28202 || w.Ports[1].HostPort != 28203 {
		t.Fatalf("host ports = %+v %v", w.Ports, err)
	}
	used, err := st.AppJobMasterPorts(a.ID)
	if err != nil || !used[28202] || !used[28203] {
		t.Fatalf("ports runs and instances stay clear of = %v %v", used, err)
	}
	pool := []int{9001, 9002, 9003}
	if port, err := st.AssignAppEntryPort(inst.ID, pool); err != nil || port != 9001 {
		t.Fatalf("instance entry port = %d %v", port, err)
	}
	port, err := st.AssignAppWorkspaceEntryPort(w.ID, "web", pool)
	if err != nil || port != 9002 {
		t.Fatalf("workspace entry port = %d %v", port, err)
	}
	if again, err := st.AssignAppWorkspaceEntryPort(w.ID, "web", pool); err != nil || again != 9002 {
		t.Fatalf("again = %d %v", again, err)
	}
	other := newInstance(t, st, "app-000000000002", "other", "burn", a.ID)
	if port, err := st.AssignAppEntryPort(other.ID, pool); err != nil || port != 9003 {
		t.Fatalf("second instance entry port = %d %v", port, err)
	}
	got, gotPort, err := st.AppWorkspaceByEntryPort(9002)
	if err != nil || got.ID != w.ID || gotPort.Name != "web" || gotPort.HostPort != 28203 {
		t.Fatalf("by entry port = %+v %+v %v", got, gotPort, err)
	}
	if _, _, err := st.AppWorkspaceByEntryPort(9009); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("unknown entry port: %v", err)
	}
	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AppWorkspaceByEntryPort(9002); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("a stopped workspace keeps its entry port: %v", err)
	}
	// The host ports stay reserved while it is stopped.
	if used, _ := st.AppJobMasterPorts(a.ID); !used[28202] {
		t.Fatal("a stopped workspace gave its host port up")
	}
}

// What the node reports: a running container of the generation is created;
// a report from another node, an old generation or an old binding is
// dropped; a running container of a workspace to stop reads stopping; a
// failure releases the cards; a delete waits for the node's removal, which
// deletes every row.
func TestWorkspaceStatuses(t *testing.T) {
	st, a, b, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000030", "dev", inst, a.ID, approw.WorkspaceCards{Indexes: []int{0}}))
	if err != nil {
		t.Fatal(err)
	}
	report(t, st, b.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 7, 1)
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspacePending || got.Created {
		t.Fatalf("a foreign or old report landed: %+v", got)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	got, _ := st.AppWorkspaceByID(w.ID)
	if got.State != proto.WorkspaceRunning || !got.Created || got.StartedAt == nil {
		t.Fatalf("running = %+v", got)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 9)
	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceStopping {
		t.Fatalf("still running while stopping = %+v", got)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1)
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceStopped || got.StoppedAt == nil {
		t.Fatalf("stopped = %+v", got)
	}
	if _, err := st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID, Cards: approw.WorkspaceCards{Indexes: []int{0}}}); err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1) // predates the start
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspacePending {
		t.Fatalf("a stale stopped report = %+v", got)
	}
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, State: proto.WorkspaceFailed, Generation: 1, Binding: 1,
		Code: proto.ErrorWorkspaceContainerLost, Message: "gone"}}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.AppWorkspaceByID(w.ID)
	if got.State != proto.WorkspaceFailed || got.Code != proto.ErrorWorkspaceContainerLost || len(got.Held) != 0 {
		t.Fatalf("failed = %+v", got)
	}
	if _, err := st.StartAppWorkspace(approw.WorkspaceStart{ID: w.ID}); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("a lost container started again: %v", err)
	}

	got, err = st.DeleteAppWorkspace(w.ID, false)
	if err != nil || got.State != proto.WorkspaceDeleting || got.Desired != proto.WorkspaceDesiredDeleted {
		t.Fatalf("deleting = %+v %v", got, err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1)
	if got, _ := st.AppWorkspaceByID(w.ID); got.State != proto.WorkspaceDeleting {
		t.Fatalf("a report while deleting = %+v", got)
	}
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, Removed: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppWorkspaceByID(w.ID); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("removed workspace = %v", err)
	}
	for _, model := range []any{&AppWorkspaceArg{}, &AppWorkspaceEnv{}, &AppWorkspaceLabel{}, &AppWorkspaceMount{}, &AppWorkspacePort{}} {
		var n int64
		st.db.Model(model).Where("workspace_id = ?", w.ID).Count(&n)
		if n != 0 {
			t.Fatalf("%T rows left: %d", model, n)
		}
	}
	var cards int64
	st.db.Model(&AppJobRunCard{}).Where("run_id = ?", w.ID).Count(&cards)
	if cards != 0 {
		t.Fatalf("card rows left: %d", cards)
	}
}

// A workspace's image is registered with the copies its app declares for
// it: the app's own row takes them, a row of another app's series is left
// alone.
func TestWorkspaceImageSources(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000041", "dev", inst, a.ID, approw.WorkspaceCards{}))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterWorkspaceImage(inst.App, w.Image, nil); err != nil {
		t.Fatal(err)
	}
	if row, err := st.ResolveImageRef(w.Image); err != nil || row.RegistrySources != "[]" {
		t.Fatalf("registered without sources: %+v %v", row, err)
	}
	// A template's image with the copies the app declares: the app's own
	// row takes them; a row of another app's series is left alone.
	copies := []string{"quay.io/gpuworks/app-workspaces-ssh-base:0.1.3"}
	if err := st.RegisterWorkspaceImage(inst.App, w.Image, copies); err != nil {
		t.Fatal(err)
	}
	if row, _ := st.ResolveImageRef(w.Image); row.RegistrySources != `["quay.io/gpuworks/app-workspaces-ssh-base:0.1.3"]` {
		t.Fatalf("sources %s", row.RegistrySources)
	}
	if err := st.RegisterWorkspaceImage("other-app", w.Image, []string{"mirror.example/x:1"}); err != nil {
		t.Fatal(err)
	}
	if row, _ := st.ResolveImageRef(w.Image); row.RegistrySources != `["quay.io/gpuworks/app-workspaces-ssh-base:0.1.3"]` {
		t.Fatalf("another app changed the row: %s", row.RegistrySources)
	}
	if err := st.RegisterWorkspaceImage("other-app", "example/fresh:1", []string{"quay.io/example/fresh:1"}); err != nil {
		t.Fatal(err)
	}
	if row, err := st.ResolveImageRef("example/fresh:1"); err != nil || row.RegistrySources != `["quay.io/example/fresh:1"]` {
		t.Fatalf("a new row with sources: %+v %v", row, err)
	}
}

// A snapshot: one at a time, the workspace snapshotting until its node
// reports; a success lists the image in the catalog (source snapshot,
// present on the node with its size); the workspace's image is used while
// the workspace exists, stopped or not, and a used image is not deleted.
func TestWorkspaceSnapshotsAndImages(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000040", "dev", inst, a.ID, approw.WorkspaceCards{}))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterWorkspaceImage(inst.App, w.Image, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RegisterWorkspaceImage(inst.App, w.Image, nil); err != nil {
		t.Fatalf("second registration: %v", err)
	}
	if _, err := st.RequestAppWorkspaceSnapshot(w.ID, approw.WorkspaceSnapshot{Name: "base"}); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("snapshot of a pending workspace: %v", err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	w, err = st.RequestAppWorkspaceSnapshot(w.ID, approw.WorkspaceSnapshot{Name: "base", Description: "tools", Exclude: []string{"/tmp"}, MaxBytes: 1 << 30})
	if err != nil || w.State != proto.WorkspaceSnapshotting || w.Snapshot.Seq != 1 || w.Snapshot.State != approw.SnapshotRunning ||
		w.Snapshot.Ref != proto.WorkspaceSnapshotRef(w.ID, 1) || !slices.Equal(w.Snapshot.Exclude, []string{"/tmp"}) {
		t.Fatalf("snapshotting = %+v %v", w, err)
	}
	if _, err := st.RequestAppWorkspaceSnapshot(w.ID, approw.WorkspaceSnapshot{Name: "again"}); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("a second snapshot at once: %v", err)
	}
	if err := st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: a.ID, ID: w.ID, State: proto.WorkspaceRunning, Generation: 1, Binding: 1, Container: true,
		Snapshot: &approw.WorkspaceSnapshotReport{Seq: 1, State: approw.SnapshotSucceeded, ImageID: "sha256:abc", SizeBytes: 123 << 20}}}); err != nil {
		t.Fatal(err)
	}
	w, _ = st.AppWorkspaceByID(w.ID)
	if w.State != proto.WorkspaceRunning || w.Snapshot.State != approw.SnapshotSucceeded || w.Snapshot.ImageID == 0 || w.Snapshot.SizeBytes != 123<<20 {
		t.Fatalf("snapshot done = %+v", w)
	}
	img, err := st.GetImage(w.Snapshot.ImageID)
	if err != nil || img.Source != ImageSourceSnapshot || img.ImageRef != w.Snapshot.Ref || img.Name != "base" {
		t.Fatalf("snapshot image = %+v %v", img, err)
	}
	var presence ImageNode
	if err := st.db.Where("image_version_id = ? AND node_id = ?", img.ID, a.ID).First(&presence).Error; err != nil ||
		presence.State != ImageStatePresent || presence.SizeBytes != 123<<20 {
		t.Fatalf("presence = %+v %v", presence, err)
	}
	var series ImageSeries
	if err := st.db.First(&series, img.SeriesID).Error; err != nil || series.Purpose != ImagePurposeWorkspace || series.Name != WorkspaceImageSeries(inst.App) {
		t.Fatalf("series = %+v %v", series, err)
	}

	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	counts, err := st.ImageReferenceCounts([]string{"example/dev:1", img.ImageRef})
	if err != nil || counts["example/dev:1"] != 1 || counts[img.ImageRef] != 0 {
		t.Fatalf("counts = %v %v", counts, err)
	}
	var devImage Image
	if err := st.db.Where("image_ref = ?", "example/dev:1").First(&devImage).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteImage(devImage.ID); !errors.Is(err, ErrReferenced) {
		t.Fatalf("delete of a stopped workspace's image: %v", err)
	}
	if err := st.DeleteImage(img.ID); err != nil {
		t.Fatalf("delete of an unused snapshot image: %v", err)
	}
}

// A recreate needs a stopped workspace, keeps a port's host port by name,
// gives a new port one and bumps the generation; the description and the
// labels change without one.
func TestWorkspaceRecreateAndMeta(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	w, err := st.CreateAppWorkspace(newWorkspace("ws-000000000050", "dev", inst, a.ID, approw.WorkspaceCards{Indexes: []int{0}}))
	if err != nil {
		t.Fatal(err)
	}
	re := approw.WorkspaceRecreate{ID: w.ID, Image: "example/dev:2", Env: []approw.WorkspaceEnv{{Name: "B", Value: "2"}},
		Ports:     []approw.WorkspacePort{{Name: "ssh", Port: 2222, Protocol: approw.PortTCP}, {Name: "lab", Port: 8889, Protocol: approw.PortHTTP}},
		PortStart: 28200, PortEnd: 28999}
	if _, err := st.RecreateAppWorkspace(re); !errors.Is(err, approw.ErrWorkspaceState) {
		t.Fatalf("recreate of a pending workspace: %v", err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	if _, err := st.StopAppWorkspace(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceStopped, 1, 1)
	got, err := st.RecreateAppWorkspace(re)
	if err != nil || got.Generation != 2 || got.Created || got.Image != "example/dev:2" || len(got.Env) != 1 || got.Env[0].Name != "B" ||
		len(got.Args) != 0 || got.State != proto.WorkspaceStopped || len(got.LastCards) != 0 {
		t.Fatalf("recreated = %+v %v", got, err)
	}
	host, was := map[string]int{}, map[string]int{}
	for _, p := range got.Ports {
		host[p.Name] = p.HostPort
	}
	for _, p := range w.Ports {
		was[p.Name] = p.HostPort
	}
	if host["ssh"] != was["ssh"] || host["lab"] == 0 || host["lab"] == host["ssh"] || host["lab"] == was["ssh"] {
		t.Fatalf("ports = %+v (was %+v)", got.Ports, w.Ports)
	}
	desc := "notebook"
	got, err = st.UpdateAppWorkspaceMeta(w.ID, &desc, []approw.WorkspaceLabel{{Key: "owner", Value: "ann"}})
	if err != nil || got.Description != "notebook" || len(got.Labels) != 1 || got.Labels[0].Key != "owner" || got.Generation != 2 {
		t.Fatalf("meta = %+v %v", got, err)
	}
}

// Lifetime, activity, grants and an immediate delete.
func TestWorkspaceLifetimeActivityAndGrants(t *testing.T) {
	st, a, _, inst := jobsStore(t)
	in := newWorkspace("ws-000000000060", "dev", inst, a.ID, approw.WorkspaceCards{})
	in.MaxLifetimeSeconds = 60
	w, err := st.CreateAppWorkspace(in)
	if err != nil {
		t.Fatal(err)
	}
	report(t, st, a.ID, w.ID, proto.WorkspaceRunning, 1, 1)
	if past, err := st.AppWorkspacesPastLifetime(time.Now(), 10); err != nil || len(past) != 0 {
		t.Fatalf("past now = %+v %v", past, err)
	}
	past, err := st.AppWorkspacesPastLifetime(time.Now().Add(2*time.Minute), 10)
	if err != nil || len(past) != 1 || past[0].ID != w.ID {
		t.Fatalf("past later = %+v %v", past, err)
	}
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	for _, kind := range []string{"terminal", "tunnel", "http"} {
		if err := st.TouchAppWorkspace(w.ID, kind, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.TouchAppWorkspace(w.ID, "ssh", at); err == nil {
		t.Fatal("an unknown activity was recorded")
	}
	w, _ = st.AppWorkspaceByID(w.ID)
	if w.LastTerminalAt == nil || !w.LastTunnelAt.Equal(at) || !w.LastHTTPAt.Equal(at) {
		t.Fatalf("activity = %+v", w)
	}
	grants := []approw.StorageMountGrant{{StorageID: 3, PathPrefix: "datasets", ReadOnly: true}, {StorageID: 3, PathPrefix: "datasets", ReadOnly: true},
		{StorageID: 4, PathPrefix: "", ReadOnly: false}}
	if err := st.SetAppStorageMountGrants("burn", grants); err != nil {
		t.Fatal(err)
	}
	got, err := st.AppStorageMountGrants("burn")
	if err != nil || len(got) != 2 || got[0] != grants[0] || got[1] != grants[2] {
		t.Fatalf("grants = %+v %v", got, err)
	}
	if err := st.SetAppStorageMountGrants("burn", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppStorageMountGrants("burn"); len(got) != 0 {
		t.Fatalf("cleared grants = %+v", got)
	}
	before, err := st.DeleteAppWorkspace(w.ID, true)
	if err != nil || before.ID != w.ID {
		t.Fatalf("immediate delete = %+v %v", before, err)
	}
	if _, err := st.AppWorkspaceByID(w.ID); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("deleted workspace = %v", err)
	}
}

// Migration 331 adds the workspace tables, the storage mount grants and the
// card holder: every existing claim, held or not, is a job run's; a
// failure rolls back the column, the tables and the marker; it runs again
// unchanged.
func TestAppWorkspacesMigration(t *testing.T) {
	db := oldJobRunsDB(t)
	if err := migrateDB(db, []migration{migrationByName(t, "app_job_run_ranks")}); err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "app_workspaces")
	if m.Version != 331 {
		t.Fatalf("app_workspaces is migration %d", m.Version)
	}
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 || db.Migrator().HasColumn("app_job_run_cards", "holder") || db.Migrator().HasTable("app_workspaces") ||
		db.Migrator().HasTable("app_storage_mount_grants") {
		t.Fatal("the failed migration left a change behind")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for table, cols := range map[string][]string{
		"app_job_run_cards":        {"holder"},
		"app_workspaces":           {"id", "instance_id", "name", "node_id", "desired", "state", "generation", "binding", "created", "image", "run_as_user", "gpu_rule", "wait_since", "snapshot_seq", "snapshot_image_id", "last_http_at"},
		"app_workspace_args":       {"workspace_id", "list", "pos", "value"},
		"app_workspace_envs":       {"workspace_id", "name", "value"},
		"app_workspace_labels":     {"workspace_id", "key", "value"},
		"app_workspace_mounts":     {"workspace_id", "pos", "kind", "source_path", "storage_id", "model_id", "target", "read_only"},
		"app_workspace_ports":      {"workspace_id", "name", "port", "protocol", "node_id", "host_port", "entry_port"},
		"app_storage_mount_grants": {"app", "storage_id", "path_prefix", "read_only"},
	} {
		for _, col := range cols {
			if !db.Migrator().HasColumn(table, col) {
				t.Fatalf("%s.%s is missing", table, col)
			}
		}
	}
	for _, index := range []struct{ table, name string }{
		{"app_workspaces", "idx_app_workspaces_instance_name"}, {"app_workspaces", "idx_app_workspaces_node"},
		{"app_workspaces", "idx_app_workspaces_waiting"}, {"app_workspaces", "idx_app_workspaces_waiting_node"},
		{"app_workspaces", "idx_app_workspaces_lifetime"}, {"app_workspaces", "idx_app_workspaces_image"},
		{"app_workspace_ports", "idx_app_workspace_ports_host"}, {"app_workspace_ports", "idx_app_workspace_ports_entry"},
		{"app_job_run_cards", "idx_app_job_run_cards_held"},
	} {
		if !db.Migrator().HasIndex(index.table, index.name) {
			t.Fatalf("%s is missing", index.name)
		}
	}
	var rows []AppJobRunCard
	if err := db.Order("run_id, gpu_index").Find(&rows).Error; err != nil || len(rows) != 3 {
		t.Fatalf("old cards = %+v %v", rows, err)
	}
	for _, r := range rows {
		if r.Holder != approw.HolderJobRun || r.Held != (r.RunID == "jobrun-000000000002") {
			t.Fatalf("old card = %+v", r)
		}
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
}

// The workspaces' reads walk their indexes: an instance's and a node's
// workspaces, the waiting ones (and a node's), the running ones with a
// lifetime, a node's host ports, the entry ports, the image counts, an
// instance's held cards.
func TestWorkspaceReadsUseIndexes(t *testing.T) {
	st, _, _, _ := jobsStore(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		var steps []struct {
			Detail string `gorm:"column:detail"`
		}
		if err := st.db.Raw("EXPLAIN QUERY PLAN "+query, args...).Scan(&steps).Error; err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range steps {
			out = append(out, s.Detail)
		}
		return strings.Join(out, "; ")
	}
	for _, tc := range []struct {
		query string
		args  []any
		want  string
	}{
		{"SELECT * FROM app_workspaces WHERE instance_id = ?", []any{"app-1"}, "idx_app_workspaces_instance_name"},
		{"SELECT * FROM app_workspaces WHERE node_id = ? ORDER BY id", []any{1}, "idx_app_workspaces_node"},
		{"SELECT COUNT(*) FROM app_workspaces WHERE node_id = ?", []any{1}, "idx_app_workspaces_node"},
		{"SELECT * FROM " + workspacesWaiting + " WHERE " + workspaceWaitingState + " ORDER BY wait_since, id LIMIT 64", nil, "idx_app_workspaces_waiting"},
		{"SELECT id, wait_since, gpu_rule FROM " + workspacesWaitingNode + " WHERE node_id = ? AND " + workspaceWaitingState, []any{1}, "idx_app_workspaces_waiting_node"},
		{"SELECT * FROM app_workspaces INDEXED BY idx_app_workspaces_lifetime WHERE state = 'running' AND max_lifetime_seconds > 0 AND started_at IS NOT NULL ORDER BY started_at", nil, "idx_app_workspaces_lifetime"},
		{"SELECT host_port FROM app_workspace_ports WHERE node_id = ? AND host_port > 0", []any{1}, "idx_app_workspace_ports_host"},
		{"SELECT entry_port FROM app_workspace_ports WHERE entry_port > 0", nil, "idx_app_workspace_ports_entry"},
		{"SELECT * FROM app_workspace_ports WHERE entry_port > 0 AND entry_port = ?", []any{9001}, "idx_app_workspace_ports_entry"},
		{"SELECT image, COUNT(*) FROM app_workspaces WHERE image IN (?, ?) GROUP BY image", []any{"a", "b"}, "idx_app_workspaces_image"},
		{"SELECT COUNT(*) FROM app_job_run_cards AS c JOIN app_workspaces AS w ON w.id = c.run_id WHERE c.held AND c.holder = 'workspace' AND w.instance_id = ?", []any{"app-1"}, "idx_app_workspaces_instance_name"},
		{"SELECT * FROM app_job_run_cards WHERE run_id IN (?, ?) AND holder = 'workspace' ORDER BY run_id, node_rank, gpu_index", []any{"a", "b"}, "app_job_run_cards"},
	} {
		got := plan(tc.query, tc.args...)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "SCAN app_workspaces") && !strings.Contains(got, "USING INDEX") ||
			strings.Contains(got, "SCAN app_workspace_ports") || strings.Contains(got, "SCAN app_job_run_cards") || strings.Contains(got, "TEMP B-TREE") {
			t.Fatalf("%s: plan %q, want %s", tc.query, got, tc.want)
		}
	}
}
