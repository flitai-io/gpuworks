package docker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// A failed run can leave an empty --cidfile with or without a container.
// Only the daemon knows the ID, and the name can already belong to another run.
func TestEmptyCIDReconciliation(t *testing.T) {
	const id = emptyCIDContainer
	for _, tc := range []struct {
		name, inspect          string
		killed, freed, removed bool
	}{
		{"created", "owned", false, true, true},
		{"retried after name reuse", "retry", false, true, true},
		{"no container", "absent", false, true, false},
		{"different launch", "other", false, false, false},
		{"inspect failed", "offline", false, false, false},
		{"killed before creation", "absent", true, false, false},
		{"killed after creation", "owned", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("STATE", dir)
			t.Setenv("OUTCOME", tc.inspect)
			t.Setenv("KILL", fmt.Sprint(tc.killed))
			t.Setenv("CONTAINER", id)
			installEmptyCIDDocker(t)
			driver := New()
			spec := runtime.WorkloadSpec{Name: "demo", Image: "model", Labels: map[string]string{"gpuworks.instance": "same"}}
			if _, err := driver.Run(t.Context(), spec); err == nil {
				t.Fatal("expected a failed run")
			}
			if len(spec.Labels) != 1 {
				t.Fatal("run modified the desired labels")
			}
			if tc.inspect == "retry" {
				if _, err := driver.Status(t.Context(), spec.Name); err == nil || !strings.Contains(err.Error(), "cleanup pending") {
					t.Fatalf("first removal: %v", err)
				}
			}
			err := driver.Remove(t.Context(), spec.Name)
			if !tc.freed && errors.Is(err, runtime.ErrContainerNotFound) {
				t.Fatal("unconfirmed creation reported as a missing container")
			}
			if (err == nil) != tc.freed {
				t.Fatalf("remove=%v, want released=%t", err, tc.freed)
			}
			data, err := os.ReadFile(filepath.Join(dir, "removed"))
			if tc.removed {
				want := "rm -f " + id
				if tc.inspect == "retry" {
					want += "\n" + want
				}
				if err != nil || strings.TrimSpace(string(data)) != want {
					t.Fatalf("removed %q, %v; must remove only the proven ID", data, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected removal %q, %v", data, err)
			}
			driver.runMu.Lock()
			pending := driver.pendingRuns[spec.Name] != nil
			driver.runMu.Unlock()
			if pending == tc.freed {
				t.Fatalf("pending=%v, want released=%v", pending, tc.freed)
			}
		})
	}
}

func installEmptyCIDDocker(t *testing.T) {
	t.Helper()
	installFakeDocker(t, `case "$1" in
run)
 for arg do
  case "$arg" in gpuworks.run-attempt=*) echo "${arg#*=}" >"$STATE/attempt";; esac
 done
 while [ "$1" != --cidfile ]; do shift; done
 : > "$2"
 case "${WAIT_FOR:-}" in
 grace) while [ ! -f "$STATE/release" ]; do sleep 0.01; done;;
 kill) exec sleep 30;;
 esac
 if [ "$KILL" = true ]; then kill -KILL $$; fi
 exit 125;;
inspect)
 if [ -e "$STATE/removed" ] && [ "$OUTCOME" = reuse ]; then echo "true|0|false|healthy"; exit 0; fi
 exit 1;;
container)
 case "$OUTCOME" in
 absent) echo 'Error: No such container' >&2; exit 1;;
 offline) echo 'cannot connect to Docker daemon' >&2; exit 1;;
 owned|retry) attempt=$(cat "$STATE/attempt")
   if [ -e "$STATE/removed" ]; then attempt=replacement; fi;;
 other) attempt=other;;
 esac
 printf '{"Id":"%s","Image":"sha256:abc","Config":{"Labels":{"gpuworks.run-attempt":"%s"}}}\n' "$CONTAINER" "$attempt";;
rm) echo "$*" >>"$STATE/removed"
 if [ "$OUTCOME" = retry ] && [ ! -e "$STATE/first" ]; then touch "$STATE/first"; exit 1; fi;;
*) exit 1;;
esac`)
}

const emptyCIDContainer = "e573c4f5305b0eb09e6a93a5594fb59b59b65a522126706ee900f48693f46239"

func TestTimedOutRunWithEmptyCID(t *testing.T) {
	for _, tc := range []struct {
		name, waitFor, outcome string
	}{
		{"created before graceful exit", "grace", "owned"},
		{"absent after graceful exit", "grace", "absent"},
		{"absent after forced kill", "kill", "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("STATE", dir)
			t.Setenv("CONTAINER", emptyCIDContainer)
			t.Setenv("OUTCOME", tc.outcome)
			t.Setenv("WAIT_FOR", tc.waitFor)
			t.Setenv("KILL", "false")
			installEmptyCIDDocker(t)
			runTimeout, abandonGrace = 100*time.Millisecond, 10*time.Second
			if tc.waitFor == "kill" {
				abandonGrace = 300 * time.Millisecond
			}
			t.Cleanup(func() { runTimeout, abandonGrace = 0, 0 })
			d := New()
			spec := runtime.WorkloadSpec{Name: "demo", Image: "model"}
			if _, err := d.Run(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("expected run timeout, got %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(15 * time.Second)
			for {
				d.runMu.Lock()
				pending := d.pendingRuns[spec.Name]
				d.runMu.Unlock()
				if pending == nil {
					t.Fatal("lost the empty CID record before reconciliation")
				}
				if pending.cleanupErr != nil {
					if !errors.Is(pending.cleanupErr, errEmptyContainerID) {
						t.Fatalf("missing empty CID: %v", pending.cleanupErr)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("timed-out client never reaped")
				}
				time.Sleep(10 * time.Millisecond)
			}
			err := d.Remove(t.Context(), spec.Name)
			if tc.waitFor == "kill" {
				if !errors.Is(err, runtime.ErrRunClientKilled) {
					t.Fatalf("must retain uncertain creation after kill, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "removed"))
			if tc.outcome == "owned" {
				if err != nil || strings.TrimSpace(string(data)) != "rm -f "+emptyCIDContainer {
					t.Fatalf("wrong cleanup %q: %v", data, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected removal %q: %v", data, err)
			}
		})
	}
}

func TestPendingCleanupWithReusedName(t *testing.T) {
	for _, op := range []string{"status", "remove"} {
		t.Run(op, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("STATE", dir)
			t.Setenv("OUTCOME", "reuse")
			installEmptyCIDDocker(t)
			d := New()
			d.pendingRuns = map[string]*pendingRun{"demo": {id: emptyCIDContainer, cleanupErr: errors.New("retry cleanup")}}
			if op == "status" {
				st, err := d.Status(t.Context(), "demo")
				if err != nil || !st.Exists || !st.Running {
					t.Fatalf("replacement must remain visible: %+v, %v", st, err)
				}
			} else if err := d.Remove(t.Context(), "demo"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "removed"))
			if err != nil || strings.TrimSpace(string(data)) != "rm -f "+emptyCIDContainer {
				t.Fatalf("must remove only old ID, got %q: %v", data, err)
			}
		})
	}
}

func TestStaleRunCompletionPreservesCurrentAttempt(t *testing.T) {
	d := New()
	d.pendingRuns = map[string]*pendingRun{}
	d.finishRun("demo", "old", "", errEmptyContainerID)
	if len(d.pendingRuns) != 0 {
		t.Fatal("stale completion recreated a pending run")
	}
	current := &pendingRun{attempt: "current"}
	d.pendingRuns["demo"] = current
	d.finishRun("demo", "old", "", errEmptyContainerID)
	d.finishRun("demo", "old", "", nil)
	if d.pendingRuns["demo"] != current {
		t.Fatal("old completion changed the new attempt")
	}
}
