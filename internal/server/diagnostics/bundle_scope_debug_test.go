package diagnostics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type multiScope struct {
	deps  map[uint][]string
	nodes map[string]bool
}

func (s multiScope) DeploymentNodes(ids []uint) ([]string, error) {
	var out []string
	for _, id := range ids {
		out = append(out, s.deps[id]...)
	}
	return out, nil
}
func (s multiScope) UnknownDeployment(ids []uint) (uint, bool) {
	for _, id := range ids {
		if _, ok := s.deps[id]; !ok {
			return id, true
		}
	}
	return 0, false
}
func (s multiScope) UnknownNode(uuids []string) (string, bool) {
	for _, u := range uuids {
		if !s.nodes[u] {
			return u, true
		}
	}
	return "", false
}

type depAwareSources struct {
	fakeSources
	depInsts  map[uint][]string
	instNodes map[string]string
}

func (s *depAwareSources) DeploymentInstances(ids []uint) ([]string, error) {
	var out []string
	for _, id := range ids {
		out = append(out, s.depInsts[id]...)
	}
	return out, nil
}

func (s *depAwareSources) InstanceNodes(uuids []string) ([]string, error) {
	var out []string
	for _, u := range uuids {
		if n := s.instNodes[u]; n != "" {
			out = append(out, n)
		}
	}
	return out, nil
}

func writeTestDebugSession(t *testing.T, dir string, s DebugSession, requests map[string]string) {
	t.Helper()
	sessDir := filepath.Join(dir, s.ID)
	if err := os.MkdirAll(filepath.Join(sessDir, "requests"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "session.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "server.log"), []byte("time="+s.StartedAt.Format(time.RFC3339Nano)+" level=DEBUG msg="+s.ID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range requests {
		if err := os.WriteFile(filepath.Join(sessDir, "requests", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Regression test for GWKS-1282: collecting a diagnostics bundle for selected
// deployments must not pull in unselected deployments' debug sessions, raw
// request prompts/responses, or node debug logs — even when deployments share
// a node or were captured together in a multi-deployment debug session.
func TestBundleScopesDebugSessionsToSelectedDeploymentsAndNodes(t *testing.T) {
	m, nodes, _ := newManager(t)
	m.scope = multiScope{
		deps:  map[uint][]string{1: {"n-shared"}, 2: {"n-shared"}, 3: {"n-other"}},
		nodes: map[string]bool{"n-shared": true, "n-other": true},
	}
	nodes.online["n-shared"] = true
	nodes.online["n-other"] = true
	termForCollections(t, m, time.Second)

	now := time.Date(2026, 12, 27, 13, 45, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	ended := now.Add(-5 * time.Minute)
	started := now.Add(-15 * time.Minute)

	// S1: dep 1 only (unselected), even though it ran on n-shared.
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s1-dep1", StartedAt: started, Until: now, EndedAt: &ended,
		DeploymentIDs: []uint{1}, NodeUUIDs: []string{"n-shared"},
	}, map[string]string{
		"1-reqA.jsonl": `{"prompt":"SECRET_DEP1_PROMPT"}` + "\n",
	})
	// S2: dep 2 only (selected).
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s2-dep2", StartedAt: started, Until: now, EndedAt: &ended,
		DeploymentIDs: []uint{2}, NodeUUIDs: []string{"n-shared"},
	}, map[string]string{
		"2-reqB.jsonl": `{"prompt":"SELECTED_DEP2_PROMPT"}` + "\n",
	})
	// S3: multi-deployment session covering both dep 1 and dep 2.
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s3-multi", StartedAt: started, Until: now, EndedAt: &ended,
		DeploymentIDs: []uint{1, 2}, NodeUUIDs: []string{"n-shared", "n-other"},
	}, map[string]string{
		"1-sharedA.jsonl": `{"prompt":"SECRET_DEP1_MULTI"}` + "\n",
		"2-sharedB.jsonl": `{"prompt":"SELECTED_DEP2_MULTI"}` + "\n",
	})
	// S4: node-only session on unselected node n-other.
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s4-other-node", StartedAt: started, Until: now, EndedAt: &ended,
		NodeUUIDs: []string{"n-other"},
	}, nil)
	// S5: node-only session on selected node n-shared.
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s5-shared-node", StartedAt: started, Until: now, EndedAt: &ended,
		NodeUUIDs: []string{"n-shared"},
	}, nil)
	// S6: server-only session (no deployments or nodes); includes a rogue
	// request file to verify fail-closed filtering on requests/*.
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s6-server-only", StartedAt: started, Until: now, EndedAt: &ended,
	}, map[string]string{
		"1-rogue.jsonl": `{"prompt":"SECRET_ROGUE_PROMPT"}` + "\n",
	})

	in := now.Add(-10 * time.Minute).Format(time.RFC3339Nano)
	src := &depAwareSources{
		fakeSources: fakeSources{
			nodeTar: map[string][]byte{
				"n-shared": tarOf(t, map[string]string{
					"agent.log":                "time=" + in + " level=INFO msg=ok\n",
					"debug/s1-dep1.log":        "unselected dep 1 node debug\n",
					"debug/s2-dep2.log":        "selected dep 2 node debug\n",
					"debug/s3-multi.log":       "multi session node debug\n",
					"debug/s4-other-node.log":  "other node debug\n",
					"debug/s5-shared-node.log": "shared node debug\n",
				}),
			},
		},
		depInsts:  map[uint][]string{1: {"inst-1"}, 2: {"inst-2"}},
		instNodes: map[string]string{"inst-1": "n-shared", "inst-2": "n-shared"},
	}
	m.SetSources(src)

	b, err := m.StartBundle(context.Background(), BundleRequest{
		DeploymentIDs:        []uint{2},
		IncludeRequestBodies: true,
		RequestedBy:          "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	done := waitBundle(t, m, b.ID)
	if done.State != "ready" {
		t.Fatalf("bundle failed: %+v", done)
	}
	files := readArchive(t, m.bundleArchive(b.ID))

	// Selected deployment 2 files must be present.
	for _, want := range []string{
		"debug/s2-dep2/session.json",
		"debug/s2-dep2/server.log",
		"debug/s2-dep2/requests/2-reqB.jsonl",
		"nodes/n-shared/debug/s2-dep2.log",
		"debug/s3-multi/session.json",
		"debug/s3-multi/server.log",
		"debug/s3-multi/requests/2-sharedB.jsonl",
		"nodes/n-shared/debug/s3-multi.log",
		"debug/s5-shared-node/session.json",
		"debug/s5-shared-node/server.log",
		"nodes/n-shared/debug/s5-shared-node.log",
		"debug/s6-server-only/session.json",
		"debug/s6-server-only/server.log",
	} {
		if _, ok := files[want]; !ok {
			t.Errorf("expected archive entry %q to be present; have %v", want, keys(files))
		}
	}

	// Unselected deployment 1 and unselected node sessions must be absent.
	for _, forbidden := range []string{
		"debug/s1-dep1/session.json",
		"debug/s1-dep1/server.log",
		"debug/s1-dep1/requests/1-reqA.jsonl",
		"nodes/n-shared/debug/s1-dep1.log",
		"debug/s3-multi/requests/1-sharedA.jsonl",
		"debug/s4-other-node/session.json",
		"debug/s4-other-node/server.log",
		"nodes/n-shared/debug/s4-other-node.log",
		"debug/s6-server-only/requests/1-rogue.jsonl",
	} {
		if _, ok := files[forbidden]; ok {
			t.Errorf("forbidden archive entry %q leaked into deployment-2 bundle", forbidden)
		}
	}

	// No unselected prompt may appear anywhere in the archive.
	for name, body := range files {
		for _, secret := range []string{"SECRET_DEP1_PROMPT", "SECRET_DEP1_MULTI", "SECRET_ROGUE_PROMPT"} {
			if strings.Contains(body, secret) {
				t.Errorf("archive entry %q leaked prompt marker %q", name, secret)
			}
		}
	}

	// Node n-shared must only be asked for the matching sessions.
	if len(src.requested) != 1 {
		t.Fatalf("requested nodes = %v, want 1 call", src.requested)
	}
	gotSessions := src.requested[0][1:]
	wantSessions := []string{"s2-dep2", "s3-multi", "s5-shared-node"}
	if !slices.Equal(gotSessions, wantSessions) {
		t.Fatalf("node n-shared asked for sessions %v, want %v", gotSessions, wantSessions)
	}
}

func TestBundleEmptyAndNodeOnlyScopesExcludeDeploymentPrompts(t *testing.T) {
	m, nodes, _ := newManager(t)
	m.scope = multiScope{
		deps:  map[uint][]string{1: {"n-shared"}},
		nodes: map[string]bool{"n-shared": true, "n-other": true},
	}
	nodes.online["n-shared"] = true
	termForCollections(t, m, time.Second)

	now := time.Date(2026, 12, 27, 13, 45, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	ended := now.Add(-5 * time.Minute)
	started := now.Add(-15 * time.Minute)

	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s1-dep1", StartedAt: started, Until: now, EndedAt: &ended,
		DeploymentIDs: []uint{1}, NodeUUIDs: []string{"n-shared"},
	}, map[string]string{
		"1-req.jsonl": `{"prompt":"SECRET_DEP1"}` + "\n",
	})
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s2-node", StartedAt: started, Until: now, EndedAt: &ended,
		NodeUUIDs: []string{"n-shared"},
	}, nil)
	writeTestDebugSession(t, m.DebugDir(), DebugSession{
		ID: "s3-server", StartedAt: started, Until: now, EndedAt: &ended,
	}, nil)

	in := now.Add(-10 * time.Minute).Format(time.RFC3339Nano)
	src := &depAwareSources{
		fakeSources: fakeSources{
			nodeTar: map[string][]byte{
				"n-shared": tarOf(t, map[string]string{
					"agent.log":         "time=" + in + " level=INFO msg=ok\n",
					"debug/s1-dep1.log": "dep1 node log\n",
					"debug/s2-node.log": "node-only log\n",
				}),
			},
		},
	}
	m.SetSources(src)

	// Empty scope: only server-only debug session, zero deployment or node sessions.
	emptyBundle, err := m.StartBundle(context.Background(), BundleRequest{RequestedBy: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	done := waitBundle(t, m, emptyBundle.ID)
	if done.State != "ready" {
		t.Fatalf("empty bundle failed: %+v", done)
	}
	emptyFiles := readArchive(t, m.bundleArchive(emptyBundle.ID))
	if _, ok := emptyFiles["debug/s3-server/server.log"]; !ok {
		t.Errorf("empty-scope bundle missing server-only debug session; have %v", keys(emptyFiles))
	}
	for _, forbidden := range []string{"debug/s1-dep1/session.json", "debug/s1-dep1/requests/1-req.jsonl", "debug/s2-node/session.json"} {
		if _, ok := emptyFiles[forbidden]; ok {
			t.Errorf("empty-scope bundle leaked %q", forbidden)
		}
	}

	// Node-only scope: includes node-only session for n-shared and server-only,
	// excludes deployment-1 session and all request prompts.
	nodeBundle, err := m.StartBundle(context.Background(), BundleRequest{NodeUUIDs: []string{"n-shared"}, RequestedBy: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	done = waitBundle(t, m, nodeBundle.ID)
	if done.State != "ready" {
		t.Fatalf("node-only bundle failed: %+v", done)
	}
	nodeFiles := readArchive(t, m.bundleArchive(nodeBundle.ID))
	for _, want := range []string{"debug/s2-node/session.json", "nodes/n-shared/debug/s2-node.log", "debug/s3-server/server.log"} {
		if _, ok := nodeFiles[want]; !ok {
			t.Errorf("node-only bundle missing %q; have %v", want, keys(nodeFiles))
		}
	}
	for _, forbidden := range []string{"debug/s1-dep1/session.json", "debug/s1-dep1/requests/1-req.jsonl", "nodes/n-shared/debug/s1-dep1.log"} {
		if _, ok := nodeFiles[forbidden]; ok {
			t.Errorf("node-only bundle leaked %q", forbidden)
		}
	}
}
