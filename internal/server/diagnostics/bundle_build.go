package diagnostics

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/logging"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/stallwatch"
)

// agentLogBytes bounds a node's agent log in a collection (agent.log and its
// previous generation are 10 MiB each).
const agentLogBytes = int64(24 << 20)

// nodeExtraDiagBytes bounds each supplemental node diagnostics text file
// (such as dmesg-hardware.log or accelerator-links.txt).
const nodeExtraDiagBytes = int64(256 << 10)

// doctorTimeout is how long a node's diagnosis may take (the server's own
// wait for one, troubleshooting: agent caps it at 100 s).
const doctorTimeout = 2*time.Minute + 10*time.Second

// buildBundle writes the collection's archive. Parts are staged in a work
// directory (a tar entry needs its size up front), then packed; the archive
// appears under its name only when complete.
func (m *Manager) buildBundle(ctx context.Context, b Bundle) (Bundle, error) {
	work := filepath.Join(m.BundleDir(), b.ID+".work")
	if err := m.mkdirAll(work, 0o700); err != nil {
		b.Items = stageFailedItems(b, err)
		return b, m.classifyBundleError(err)
	}
	defer os.RemoveAll(work)
	var mu sync.Mutex
	var entries []stagedEntry
	add := func(item BundleItem, entry *stagedEntry) {
		mu.Lock()
		defer mu.Unlock()
		b.Items = append(b.Items, item)
		if entry != nil {
			entries = append(entries, *entry)
		}
	}
	stage := func(name string, write func(io.Writer) (int64, bool, error)) {
		local := filepath.Join(work, filepath.FromSlash(name))
		if err := m.mkdirAll(filepath.Dir(local), 0o700); err != nil {
			add(failedItem(name, messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
			return
		}
		f, err := m.createFile(local)
		if err != nil {
			add(failedItem(name, messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
			return
		}
		n, truncated, err := write(f)
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			if isStorageFullError(err) {
				add(failedItem(name, messages.CheckDiagnosticsItemStageFailed, err, n), nil)
				return
			}
			add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, n), &stagedEntry{name: name, path: local})
			return
		}
		add(collectedItem(name, n, truncated), &stagedEntry{name: name, path: local})
	}

	// The server's disks first: when one is full, nothing later may fit.
	stage("server/disk.json", func(w io.Writer) (int64, bool, error) {
		return writeServerDisk(w, m.sources.ServerDirs())
	})

	// The server machine's identity, salted.
	stage("server/host-identity.json", func(w io.Writer) (int64, bool, error) {
		return writeServerHostIdentity(w, m.hostFacts())
	})

	// The server's log in the window.
	stage("server/gpuworks-server.log", func(w io.Writer) (int64, bool, error) {
		// The log is written by its own goroutine: what it still holds
		// belongs in the collection.
		logging.Flush()
		return m.serverLogWindow(ctx, w, b.From, b.To)
	})

	// The stall reports noticed in the window, as the server wrote them:
	// what every goroutine was doing when a log write or a store operation
	// stopped coming back.
	for _, report := range stallwatch.Reports(m.stallDir()) {
		at, ok := stallwatch.ReportTime(report)
		if !ok || at.Before(b.From) || at.After(b.To) {
			continue
		}
		info, err := os.Stat(report)
		if err != nil {
			continue
		}
		name := "server/stalls/" + filepath.Base(report)
		add(collectedItem(name, info.Size(), false), &stagedEntry{name: name, path: report})
	}

	// On a control-plane cluster: every member's part, so that what the
	// cluster did can be read from all of its members' records.
	m.collectMembers(ctx, b, work, add)

	// Debug sessions that overlap the window and match the collection's scope:
	// the server's files (filtered to selected deployments' requests) and the
	// session ids each selected node is asked for.
	depSet := make(map[uint]bool, len(b.Deployments))
	for _, id := range b.Deployments {
		depSet[id] = true
	}
	sessions := m.sessionsForBundle(b, depSet)
	for _, s := range sessions {
		dir := filepath.Join(m.DebugDir(), s.ID)
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() || d.Name() == "session.json.tmp" {
				return nil //nolint:nilerr // A diagnostics bundle skips unreadable files and retains the available evidence.
			}
			relInSession, err := filepath.Rel(dir, p)
			if err != nil {
				return nil //nolint:nilerr // Skip entries whose relative path cannot be computed instead of aborting the bundle.
			}
			if strings.HasPrefix(filepath.ToSlash(relInSession), "requests/") {
				depID, ok := requestFileDeploymentID(d.Name())
				if !ok || !depSet[depID] {
					return nil
				}
			}
			rel, _ := filepath.Rel(m.DebugDir(), p)
			info, _ := d.Info()
			var size int64
			if info != nil {
				size = info.Size()
			}
			add(collectedItem("debug/"+filepath.ToSlash(rel), size, false), &stagedEntry{name: "debug/" + filepath.ToSlash(rel), path: p})
			return nil
		})
	}

	// Nodes: the agent log and session files, and a diagnosis.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, uuid := range b.Nodes {
		if !m.nodes.Online(uuid) {
			add(skippedItem("nodes/"+uuid, messages.CheckDiagnosticsNodeOffline), nil)
			continue
		}
		nodeSessions := nodeSessionsFor(sessions, uuid)
		wg.Add(1)
		go func(uuid string, nodeSessions []string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			m.collectNode(ctx, uuid, nodeSessions, b.From, b.To, work, add)
			if b.Doctor {
				stage("nodes/"+uuid+"/doctor.json", func(w io.Writer) (int64, bool, error) {
					callCtx, cancel := context.WithTimeout(ctx, doctorTimeout)
					defer cancel()
					raw, err := m.nodes.CallNode(callCtx, uuid, proto.RPCNodeDoctor, map[string]any{})
					if err != nil {
						return 0, false, err
					}
					n, err := w.Write(raw)
					return int64(n), false, err
				})
			}
		}(uuid, nodeSessions)
	}

	// Instance logs.
	for _, uuid := range b.Instances {
		stage("instances/"+uuid+".log", func(w io.Writer) (int64, bool, error) {
			cw := &countingWriter{w: w}
			truncated, err := m.sources.InstanceLogs(ctx, uuid, b.From, b.To, cw, InstanceLogBytes)
			return cw.n, truncated, err
		})
	}
	wg.Wait()

	// The related records, credentials cut to their prefix and the secrets
	// of a launch configuration left out.
	docs, err := m.sources.Snapshot(ctx, SnapshotScope{From: b.From, To: b.To, DeploymentIDs: b.Deployments, InstanceUUIDs: b.Instances, NodeUUIDs: b.Nodes})
	if err != nil {
		add(failedItem("db", messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
	}
	names := make([]string, 0, len(docs))
	for name := range docs {
		names = append(names, name)
	}
	sort.Strings(names)
	redactedDocs := make(map[string]any, len(docs))
	for _, name := range names {
		doc := docs[name]
		stage("db/"+name+".json", func(w io.Writer) (int64, bool, error) {
			redact := Redact
			if launchRecords[name] {
				redact = redactLaunchRecords
			}
			redacted, err := redact(doc)
			if err != nil {
				return 0, false, err
			}
			redactedDocs[name] = redacted
			raw, err := json.MarshalIndent(redacted, "", "  ")
			if err != nil {
				return 0, false, err
			}
			n, err := w.Write(raw)
			return int64(n), false, err
		})
	}

	// Summary markdown built purely from the already-collected metadata,
	// redacted records, and node doctor reports.
	stage("summary.md", func(w io.Writer) (int64, bool, error) {
		text := renderBundleSummary(b, redactedDocs, work)
		n, err := io.WriteString(w, text)
		return int64(n), false, err
	})

	sort.Slice(b.Items, func(i, j int) bool { return b.Items[i].Path < b.Items[j].Path })
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	if err := m.pack(b, entries); err != nil {
		return b, m.classifyBundleError(err)
	}
	return b, nil
}

type stagedEntry struct{ name, path string }

// pack writes manifest.json and the staged entries as <id>.tar.gz.
func (m *Manager) pack(b Bundle, entries []stagedEntry) error {
	tmp := m.bundleArchive(b.ID) + ".tmp"
	f, err := m.createFile(tmp)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	prefix := "gpuworks-diagnostics-" + b.ID + "/"
	manifest := b
	manifest.State = "ready"
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := tw.WriteHeader(&tar.Header{Name: prefix + "manifest.json", Mode: 0o600, Size: int64(len(raw)), ModTime: m.now()}); err != nil {
		return err
	}
	if _, err := tw.Write(raw); err != nil {
		return err
	}
	for _, e := range entries {
		if err := addFileToTar(tw, e.path, prefix+e.name); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, m.bundleArchive(b.ID))
}

func addFileToTar(tw *tar.Writer, local, name string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
		return err
	}
	_, err = io.CopyN(tw, f, info.Size())
	return err
}

// serverLogWindow writes the server log's lines in the window, oldest
// generation first.
func (m *Manager) serverLogWindow(ctx context.Context, w io.Writer, from, to time.Time) (int64, bool, error) {
	return logWindow(ctx, m.sources.ServerLogFiles(), w, from, to, ServerLogBytes)
}

// sessionsForBundle returns the debug sessions that overlap b's window and
// intersect b's scope. Deployment-scoped sessions require an intersecting
// deployment; node-only sessions require an intersecting node; server-only
// sessions (no deployments and no nodes) carry no request payloads and match.
func (m *Manager) sessionsForBundle(b Bundle, depSet map[uint]bool) []DebugSession {
	entries, err := os.ReadDir(m.DebugDir())
	if err != nil {
		return nil
	}
	nodeSet := make(map[string]bool, len(b.Nodes))
	for _, u := range b.Nodes {
		nodeSet[u] = true
	}
	var out []DebugSession
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(m.DebugDir(), e.Name(), "session.json"))
		if err != nil {
			continue
		}
		var s DebugSession
		if json.Unmarshal(raw, &s) != nil || !validID(s.ID) || s.ID != e.Name() {
			continue
		}
		end := s.Until
		if s.EndedAt != nil {
			end = *s.EndedAt
		}
		if s.StartedAt.After(b.To) || end.Before(b.From) {
			continue
		}
		if !sessionMatchesBundle(s, depSet, nodeSet) {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func sessionMatchesBundle(s DebugSession, depSet map[uint]bool, nodeSet map[string]bool) bool {
	if len(s.DeploymentIDs) > 0 {
		for _, id := range s.DeploymentIDs {
			if depSet[id] {
				return true
			}
		}
		return false
	}
	if len(s.NodeUUIDs) > 0 {
		for _, u := range s.NodeUUIDs {
			if nodeSet[u] {
				return true
			}
		}
		return false
	}
	return true
}

func nodeSessionsFor(sessions []DebugSession, uuid string) []string {
	var out []string
	for _, s := range sessions {
		if len(s.NodeUUIDs) == 0 || slices.Contains(s.NodeUUIDs, uuid) {
			out = append(out, s.ID)
		}
	}
	return out
}

// requestFileDeploymentID extracts the deployment ID prefix from a recorded
// request filename (<deploymentID>-<requestID>.jsonl).
func requestFileDeploymentID(name string) (uint, bool) {
	if !strings.HasSuffix(name, ".jsonl") {
		return 0, false
	}
	prefix, _, ok := strings.Cut(name, "-")
	if !ok || prefix == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(prefix, 10, strconv.IntSize)
	if err != nil {
		return 0, false
	}
	return uint(v), true
}

// collectNode reads a node's part (diagnostics.read): its agent log, cut to
// the window, and the sessions' files as they are.
func (m *Manager) collectNode(ctx context.Context, uuid string, sessions []string, from, to time.Time, work string, add func(BundleItem, *stagedEntry)) {
	name := "nodes/" + uuid
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	rc, err := m.sources.OpenNodeFiles(callCtx, uuid, sessions)
	if err != nil {
		add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
		return
	}
	defer rc.Close()
	allowedSessions := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		allowedSessions[s] = true
	}
	limit := agentLogBytes + int64(len(sessions))*NodeDebugBytes + (1 << 20)
	tr := tar.NewReader(io.LimitReader(rc, limit))
	var logs [2][]byte // agent.log.1, agent.log
	got := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
			break
		}
		got = true
		switch clean := path.Clean(h.Name); {
		case clean == "agent.log.1" || clean == "agent.log":
			raw, _ := io.ReadAll(io.LimitReader(tr, agentLogBytes))
			if clean == "agent.log.1" {
				logs[0] = raw
			} else {
				logs[1] = raw
			}
		case clean == "dmesg-hardware.log" || clean == "accelerator-links.txt":
			local := filepath.Join(work, "nodes", uuid, clean)
			if err := m.mkdirAll(filepath.Dir(local), 0o700); err != nil {
				add(failedItem(name+"/"+clean, messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
				continue
			}
			f, err := m.createFile(local)
			if err != nil {
				add(failedItem(name+"/"+clean, messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
				continue
			}
			n, copyErr := io.Copy(f, io.LimitReader(tr, nodeExtraDiagBytes))
			closeErr := f.Close()
			if copyErr == nil {
				copyErr = closeErr
			}
			if copyErr != nil {
				code := messages.CheckDiagnosticsItemReadFailed
				if isStorageFullError(copyErr) {
					code = messages.CheckDiagnosticsItemStageFailed
				}
				add(failedItem(name+"/"+clean, code, copyErr, n), nil)
				continue
			}
			add(collectedItem(name+"/"+clean, n, false), &stagedEntry{name: name + "/" + clean, path: local})
		case strings.HasPrefix(clean, "debug/") && !strings.Contains(clean[len("debug/"):], "/"):
			sessID, ok := strings.CutSuffix(clean[len("debug/"):], ".log")
			if !ok || !allowedSessions[sessID] {
				continue
			}
			local := filepath.Join(work, "nodes", uuid, filepath.FromSlash(clean))
			if err := m.mkdirAll(filepath.Dir(local), 0o700); err != nil {
				add(failedItem(name+"/"+clean, messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
				continue
			}
			f, err := m.createFile(local)
			if err != nil {
				add(failedItem(name+"/"+clean, messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
				continue
			}
			n, copyErr := io.Copy(f, io.LimitReader(tr, NodeDebugBytes))
			closeErr := f.Close()
			if copyErr == nil {
				copyErr = closeErr
			}
			if copyErr != nil {
				code := messages.CheckDiagnosticsItemReadFailed
				if isStorageFullError(copyErr) {
					code = messages.CheckDiagnosticsItemStageFailed
				}
				add(failedItem(name+"/"+clean, code, copyErr, n), nil)
				continue
			}
			add(collectedItem(name+"/"+clean, n, false), &stagedEntry{name: name + "/" + clean, path: local})
		}
	}
	if !got {
		// An agent that predates the read closes the stream at once.
		add(skippedItem(name+"/agent.log", messages.CheckDiagnosticsAgentUnsupported), nil)
		return
	}
	local := filepath.Join(work, "nodes", uuid, "agent.log")
	if err := m.mkdirAll(filepath.Dir(local), 0o700); err != nil {
		add(failedItem(name+"/agent.log", messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
		return
	}
	f, err := m.createFile(local)
	if err != nil {
		add(failedItem(name+"/agent.log", messages.CheckDiagnosticsItemStageFailed, err, 0), nil)
		return
	}
	var written int64
	truncated := false
	var writeErr error
	for _, raw := range logs {
		n, cut, err := filterLogWindow(bytes.NewReader(raw), f, from, to, agentLogBytes-written)
		written += n
		truncated = truncated || cut
		if err != nil {
			writeErr = err
			break
		}
	}
	if closeErr := f.Close(); closeErr != nil && writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		add(failedItem(name+"/agent.log", messages.CheckDiagnosticsItemStageFailed, writeErr, written), nil)
		return
	}
	add(collectedItem(name+"/agent.log", written, truncated), &stagedEntry{name: name + "/agent.log", path: local})
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
