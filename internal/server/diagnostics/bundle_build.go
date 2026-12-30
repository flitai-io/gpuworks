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
	"strings"
	"sync"
	"sync/atomic"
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
func (m *Manager) buildBundle(ctx, archiveCtx context.Context, b Bundle) (Bundle, error) {
	if err := archiveCtx.Err(); err != nil {
		return b, err
	}
	work := filepath.Join(m.BundleDir(), b.ID+".work")
	if err := m.mkdirAll(work, 0o700); err != nil {
		b.Items = stageFailedItems(b, err)
		return b, m.classifyBundleError(err)
	}
	defer os.RemoveAll(work)
	var debugBudget atomic.Int64
	debugBudget.Store(debugExportBytes)
	var mu sync.Mutex
	var entries []stagedEntry
	add := func(item BundleItem, entry *stagedEntry) {
		mu.Lock()
		defer mu.Unlock()
		b.Items = append(b.Items, item)
		if entry != nil {
			entry.bytes = item.Bytes
			entries = append(entries, *entry)
		}
	}
	stagePart := func(name string, debug bool, write func(io.Writer) (int64, bool, error)) {
		if archiveCtx.Err() != nil {
			return
		}
		if debug && debugBudget.Load() == 0 {
			add(skippedItem(name, messages.CheckDiagnosticsExportLimit), nil)
			return
		}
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
		var out io.Writer = f
		if debug {
			out = &budgetWriter{w: f, budget: &partBudget{member: debugExportBytes, bundle: &debugBudget}}
		}
		n, truncated, err := write(out)
		if errors.Is(err, errPartBudget) {
			err, truncated = nil, true
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if debug && errors.Is(err, proto.ErrRPCUnknownMethod) {
			add(skippedItem(name, messages.CheckDiagnosticsAgentUnsupported), nil)
			return
		}
		if n == 0 && truncated && err == nil {
			add(collectedItem(name, 0, true), nil)
			return
		}
		if err != nil {
			if isStorageFullError(err) {
				add(failedItem(name, messages.CheckDiagnosticsItemStageFailed, err, n), nil)
				return
			}
			add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, n), &stagedEntry{name: name, path: local})
			return
		}
		if debug && n == 0 {
			return
		}
		add(collectedItem(name, n, truncated), &stagedEntry{name: name, path: local})
	}
	stage := func(name string, write func(io.Writer) (int64, bool, error)) { stagePart(name, false, write) }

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

	sessions := m.sessionsForBundle(b)
	for _, s := range sessions {
		if err := archiveCtx.Err(); err != nil {
			return b, err
		}
		dir := filepath.Join(m.DebugDir(), s.ID)
		prefix := "debug/" + s.ID + "/"
		localEntry(prefix+"session.json", filepath.Join(dir, "session.json"), &debugBudget, add)
		if _, err := regularInfo(filepath.Join(dir, "server.log")); err == nil {
			stagePart(prefix+"server.log", true, func(w io.Writer) (int64, bool, error) {
				f, err := os.Open(filepath.Join(dir, "server.log"))
				if err != nil {
					return 0, false, err
				}
				defer f.Close()
				return filterLogWindow(ctxReader{ctx, f}, w, b.From, b.To, min(MaxDebugBytes, debugBudget.Load()))
			})
		}
		if b.IncludeRequestBodies && len(b.Deployments) > 0 {
			if err := m.sessionRequests(ctx, s, func(id uint) bool { return slices.Contains(b.Deployments, id) }, b.From, b.To, func(r sessionRequest) { localEntry(prefix+"requests/"+r.name, r.path, &debugBudget, add) }); err != nil {
				add(failedItem(prefix+"requests", messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
			}
		}
	}

	// Nodes: the agent log and session files, and a diagnosis.
	var online []string
	var wg sync.WaitGroup
	sem := make(chan struct{}, nodeReadConcurrency)
	for _, uuid := range b.Nodes {
		if !m.nodes.Online(uuid) {
			add(skippedItem("nodes/"+uuid, messages.CheckDiagnosticsNodeOffline), nil)
			continue
		}
		online = append(online, uuid)
		nodeSessions := nodeSessionsFor(sessions, uuid)
		wg.Add(1)
		go func(uuid string, nodeSessions []string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-archiveCtx.Done():
				return
			}
			if archiveCtx.Err() != nil {
				return
			}
			m.collectNode(ctx, uuid, nodeSessions, b.From, b.To, work, false, &debugBudget, add)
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
	if err := archiveCtx.Err(); err != nil {
		return b, err
	}

	// Timed captures have priority. Reserve a share for each online node
	// before exporting the local rolling log, then share the remainder.
	source, ok := m.sources.(interface {
		OpenNodeRolling(context.Context, string, time.Time, time.Time, int64) (io.ReadCloser, error)
	})
	if !ok {
		online = nil
	}
	if m.rolling != nil {
		stagePart("debug/rolling/server.log", true, func(w io.Writer) (int64, bool, error) {
			cw := &countingWriter{w: w}
			cut, err := m.rolling.WriteRecentLogs(ctx, b.From, b.To, cw, debugBudget.Load()/int64(1+len(online)))
			return cw.n, cut, err
		})
	}
	if len(online) > 0 {
		limit := min(int64(MaxAgentMiB)<<20, debugBudget.Load()/int64(len(online)))
		for _, uuid := range online {
			name := "nodes/" + uuid + "/debug/rolling.log"
			if limit == 0 {
				add(skippedItem(name, messages.CheckDiagnosticsExportLimit), nil)
				continue
			}
			wg.Go(func() {
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-archiveCtx.Done():
					return
				}
				stagePart(name, true, func(w io.Writer) (int64, bool, error) {
					callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
					defer cancel()
					r, err := source.OpenNodeRolling(callCtx, uuid, b.From, b.To, limit)
					if err != nil {
						return 0, false, err
					}
					defer closeOnCancel(callCtx, r)()
					return copyRollingLogs(w, ctxReader{callCtx, r}, limit)
				})
			})
		}
		wg.Wait()
		if err := archiveCtx.Err(); err != nil {
			return b, err
		}
	}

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
	if err := m.pack(archiveCtx, b, entries); err != nil {
		return b, m.classifyBundleError(err)
	}
	return b, nil
}

type stagedEntry struct {
	name, path    string
	offset, bytes int64
}

// pack writes manifest.json and the staged entries as <id>.tar.gz.
func (m *Manager) pack(ctx context.Context, b Bundle, entries []stagedEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tmp := m.bundleArchive(b.ID) + ".tmp"
	f, err := m.createFile(tmp)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	manifest := b
	manifest.State = "ready"
	if err := writeArchive(ctx, f, "gpuworks-diagnostics-"+b.ID+"/", manifest, entries, m.now()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, m.bundleArchive(b.ID))
}

func writeArchive(ctx context.Context, w io.Writer, prefix string, manifest any, entries []stagedEntry, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: prefix + "manifest.json", Mode: 0o600, Size: int64(len(raw)), ModTime: now}); err != nil {
		return err
	}
	if _, err := tw.Write(raw); err != nil {
		return err
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := addFileToTarContext(ctx, tw, e.path, prefix+e.name, e.offset, e.bytes); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func addFileToTar(tw *tar.Writer, local, name string) error {
	return addFileToTarContext(context.Background(), tw, local, name, 0, -1)
}
func addFileToTarContext(ctx context.Context, tw *tar.Writer, local, name string, offset, size int64) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if size < 0 {
		size = info.Size()
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: info.ModTime()}); err != nil {
		return err
	}
	_, err = io.CopyN(tw, ctxReader{ctx, io.NewSectionReader(f, offset, size)}, size)
	return err
}

// serverLogWindow writes the server log's lines in the window, oldest
// generation first.
func (m *Manager) serverLogWindow(ctx context.Context, w io.Writer, from, to time.Time) (int64, bool, error) {
	return logWindow(ctx, m.sources.ServerLogFiles(), w, from, to, ServerLogBytes)
}

// collectNode reads a node's part (diagnostics.read): its agent log, cut to
// the window, and the sessions' files as they are.
func (m *Manager) collectNode(ctx context.Context, uuid string, sessions []string, from, to time.Time, work string, sessionOnly bool, debugBudget *atomic.Int64, add addBundleItem) {
	name := "nodes/" + uuid
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	nodeReadPath := name
	if sessionOnly {
		nodeReadPath = name + "/debug/" + sessions[0] + ".log"
	}
	rc, err := m.sources.OpenNodeFiles(callCtx, uuid, sessions)
	if err != nil {
		add(failedItem(nodeReadPath, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
		return
	}
	defer closeOnCancel(callCtx, rc)()
	limit := agentLogBytes + int64(len(sessions))*NodeDebugBytes + (1 << 20)
	tr := tar.NewReader(io.LimitReader(ctxReader{callCtx, rc}, limit))
	var logs [2][]byte // agent.log.1, agent.log
	got := false

	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if callCtx.Err() != nil {
				err = callCtx.Err()
			}
			add(failedItem(nodeReadPath, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
			if sessionOnly {
				return
			}
			break
		}
		if h.Typeflag != tar.TypeReg || h.Name != path.Clean(h.Name) || seen[h.Name] {
			continue
		}
		got = true
		switch clean := h.Name; {
		case clean == "agent.log.1" || clean == "agent.log":
			seen[clean] = true
			if sessionOnly {
				continue
			}
			raw, _ := io.ReadAll(io.LimitReader(tr, agentLogBytes))
			if clean == "agent.log.1" {
				logs[0] = raw
			} else {
				logs[1] = raw
			}
		case clean == "dmesg-hardware.log" || clean == "accelerator-links.txt":
			seen[clean] = true
			if sessionOnly {
				continue
			}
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
		case strings.HasPrefix(clean, "debug/") && slices.Contains(sessions, strings.TrimSuffix(clean[len("debug/"):], ".log")) && strings.HasSuffix(clean, ".log"):
			seen[clean] = true
			if debugBudget.Load() == 0 {
				add(skippedItem(name+"/"+clean, messages.CheckDiagnosticsExportLimit), nil)
				if sessionOnly {
					return
				}
				continue
			}
			local := filepath.Join(work, "nodes", uuid, filepath.FromSlash(clean))
			item, entry := m.stageNodeDebug(callCtx, tr, h.Size, name+"/"+clean, local, sessionOnly, from, to, debugBudget)
			add(item, entry)
			if sessionOnly {
				return
			}
		}
	}
	if sessionOnly {
		add(failedItem(name+"/debug/"+sessions[0]+".log", messages.CheckDiagnosticsItemReadFailed, os.ErrNotExist, 0), nil)
		return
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

// Closing a stream unblocks an in-progress Read when its term or client ends.
func closeOnCancel(ctx context.Context, r io.Closer) func() {
	closeStream := sync.OnceFunc(func() { _ = r.Close() })
	stop := context.AfterFunc(ctx, closeStream)
	return func() { stop(); closeStream() }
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
