package computecontainer

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

func TestAdministratorsMayDoWhateverTheOwnerMay(t *testing.T) {
	cc := ccrow.ComputeContainer{TenantID: 1, UserID: 10, Created: true, Desired: proto.ComputeContainerDesiredRunning}
	owner := Caller{TenantID: 1, UserID: 10}
	for _, state := range []string{proto.ComputeContainerRunning, proto.ComputeContainerStopped, proto.ComputeContainerFailed, proto.ComputeContainerWaiting} {
		cc.State = state
		want := Actions(owner, cc)
		for name, c := range map[string]Caller{
			"tenant admin": {TenantID: 1, UserID: 11, TenantAdmin: true},
			"site admin":   {TenantID: 2, UserID: 12, PlatformAdmin: true},
		} {
			want := want
			if c.PlatformAdmin {
				want = append(slices.Clone(want), ActionNetwork)
			}
			if got := Actions(c, cc); !slices.Equal(got, want) || len(got) == 0 {
				t.Errorf("%s, %s: %v, want %v", state, name, got, want)
			}
		}
		for name, c := range map[string]Caller{
			"a colleague":            {TenantID: 1, UserID: 13},
			"another tenant's admin": {TenantID: 2, UserID: 14, TenantAdmin: true},
			"the same ID, elsewhere": {TenantID: 2, UserID: 10},
		} {
			if got := Actions(c, cc); got != nil || c.Reaches(cc) {
				t.Errorf("%s, %s: %v", state, name, got)
			}
		}
	}
}

func TestActionsFollowTheState(t *testing.T) {
	c := Caller{TenantID: 1, UserID: 10}
	base := ccrow.ComputeContainer{TenantID: 1, UserID: 10, Created: true}
	for _, tc := range []struct {
		name    string
		change  func(*ccrow.ComputeContainer)
		has, no []Action
	}{
		{"running", func(w *ccrow.ComputeContainer) { w.State = proto.ComputeContainerRunning }, []Action{ActionStop, ActionConnect, ActionRestart, ActionSave}, []Action{ActionStart, ActionKeep, ActionMove}},
		{"stopped", func(w *ccrow.ComputeContainer) { w.State = proto.ComputeContainerStopped }, []Action{ActionStart, ActionSave, ActionMove, ActionDelete}, []Action{ActionStop, ActionConnect}},
		{"waiting", func(w *ccrow.ComputeContainer) { w.State = proto.ComputeContainerWaiting }, []Action{ActionStop}, []Action{ActionStart, ActionConnect}},
		{"saving", func(w *ccrow.ComputeContainer) {
			w.State, w.Snapshot.State = proto.ComputeContainerRunning, proto.ComputeContainerSnapshotRunning
		}, []Action{ActionStop, ActionConnect}, []Action{ActionSave, ActionRestart}},
		{"lost", func(w *ccrow.ComputeContainer) {
			w.State, w.Code = proto.ComputeContainerFailed, proto.ErrorComputeContainerLost
		}, []Action{ActionDelete}, []Action{ActionStart, ActionSave, ActionLogs}},
		{"being copied", func(w *ccrow.ComputeContainer) {
			w.State, w.MovingTo = proto.ComputeContainerStopped, "cc-0"
		}, nil, []Action{ActionStart, ActionSave, ActionMove, ActionDelete}},
		{"taking files", func(w *ccrow.ComputeContainer) {
			w.State, w.MovesFrom, w.Created = proto.ComputeContainerMoving, "cc-0", false
		}, []Action{ActionDelete}, []Action{ActionStart, ActionStop, ActionSave, ActionMove}},
		{"a move that failed", func(w *ccrow.ComputeContainer) {
			w.State, w.MovesFrom, w.Created, w.Code = proto.ComputeContainerFailed, "cc-0", false, proto.ErrorComputeContainerMove
		}, []Action{ActionStart, ActionDelete}, []Action{ActionSave, ActionMove}},
		{"deleting", func(w *ccrow.ComputeContainer) { w.Desired = proto.ComputeContainerDesiredDeleted }, nil, []Action{ActionDelete, ActionStart}},
	} {
		cc := base
		tc.change(&cc)
		got := Actions(c, cc)
		for _, a := range tc.has {
			if !slices.Contains(got, a) {
				t.Errorf("%s: no %s in %v", tc.name, a, got)
			}
		}
		for _, a := range tc.no {
			if slices.Contains(got, a) {
				t.Errorf("%s: %s offered", tc.name, a)
			}
		}
	}
}

func TestEveryKeyIsWrittenOnce(t *testing.T) {
	keys := []sshkeys.Key{{UserID: 1, PublicKey: "a"}, {UserID: 2, PublicKey: "b"}, {UserID: 2, PublicKey: "a"}}
	if got := authorizedKeys(ccrow.ComputeContainer{Keys: keys}); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("%v", got)
	}
}
