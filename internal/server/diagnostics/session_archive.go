package diagnostics

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// DebugStatus is the open session, or the last one: this member's own, or
// the record of a later one another member ran (its files stay there), such
// as one that ended with the leadership term it ran in.
func (m *Manager) DebugStatus() (DebugSession, bool) {
	m.mu.Lock()
	if m.current != nil {
		defer m.mu.Unlock()
		return m.snapshotLocked(m.current), true
	}
	var last *DebugSession
	if m.last != nil {
		l := *m.last
		last = &l
	}
	m.mu.Unlock()
	if m.records != nil {
		ctx, cancel := context.WithTimeout(context.Background(), recordWait)
		rec, ok, err := m.records.LastDebugSession(ctx)
		cancel()
		if err != nil {
			m.log.Warn("debug session record not read", "err", err)
		}
		if ok && (last == nil || (rec.ID != last.ID && rec.StartedAt.After(last.StartedAt))) {
			return m.sessionFromRecord(rec), true
		}
	}
	if last != nil {
		disk, err := m.readSession(last.ID)
		last.DownloadAvailable = err == nil && disk.downloadableAt(m.now())
		return *last, true
	}
	return DebugSession{}, false
}

func (m *Manager) readSession(id string) (DebugSession, error) {
	var s DebugSession
	if !validID(id) {
		return s, os.ErrNotExist
	}
	dir := filepath.Join(m.DebugDir(), id)
	info, err := os.Lstat(dir)
	if err != nil {
		return s, err
	}
	if !info.IsDir() {
		return s, os.ErrNotExist
	}
	p := filepath.Join(dir, "session.json")
	if _, err := regularInfo(p); err != nil {
		return s, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if s.ID != id || s.StartedAt.IsZero() {
		return s, os.ErrNotExist
	}
	return s, nil
}

func regularInfo(p string) (os.FileInfo, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	return info, nil
}

func (m *Manager) sessionsIn(from, to time.Time) []DebugSession {
	dirs, _ := os.ReadDir(m.DebugDir())
	var out []DebugSession
	cutoff := m.now().Add(-SessionKeep)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		s, err := m.readSession(d.Name())
		if err == nil && sessionEnd(s).After(cutoff) && !s.StartedAt.After(to) && !sessionEnd(s).Before(from) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b DebugSession) int { return b.StartedAt.Compare(a.StartedAt) })
	return out
}

// Deployment-scoped sessions require a matching deployment even on shared nodes.
func (m *Manager) sessionsForBundle(b Bundle) []DebugSession {
	deps := make(map[uint]bool, len(b.Deployments))
	for _, id := range b.Deployments {
		deps[id] = true
	}
	nodes := make(map[string]bool, len(b.Nodes))
	for _, uuid := range b.Nodes {
		nodes[uuid] = true
	}
	return slices.DeleteFunc(m.sessionsIn(b.From, b.To), func(s DebugSession) bool {
		return !sessionMatchesBundle(s, deps, nodes)
	})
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
		if len(s.Nodes) == 0 {
			if slices.Contains(s.NodeUUIDs, uuid) {
				out = append(out, s.ID)
			}
			continue
		}
		for _, node := range s.Nodes {
			if node.UUID == uuid && node.State == "collecting" {
				out = append(out, s.ID)
				break
			}
		}
	}
	return out
}

func sessionEnd(s DebugSession) time.Time {
	if s.EndedAt != nil {
		return *s.EndedAt
	}
	return s.Until
}

type addBundleItem func(BundleItem, *stagedEntry)

func localEntry(name, p string, budget *atomic.Int64, add addBundleItem) {
	info, err := regularInfo(p)
	if err != nil {
		add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
		return
	}
	// Raw exchanges and JSON manifests must remain whole.
	for {
		left := budget.Load()
		if info.Size() > left {
			add(skippedItem(name, messages.CheckDiagnosticsExportLimit), nil)
			return
		}
		if budget.CompareAndSwap(left, left-info.Size()) {
			break
		}
	}
	add(collectedItem(name, info.Size(), false), &stagedEntry{name: name, path: p, bytes: info.Size()})
}

func (m *Manager) stageNodeDebug(ctx context.Context, r io.Reader, size int64, name, local string, sessionOnly bool, from, to time.Time, debugBudget *atomic.Int64) (BundleItem, *stagedEntry) {
	if err := m.mkdirAll(filepath.Dir(local), 0o700); err != nil {
		return failedItem(name, messages.CheckDiagnosticsItemStageFailed, err, 0), nil
	}
	f, err := m.createFile(local)
	if err != nil {
		return failedItem(name, messages.CheckDiagnosticsItemStageFailed, err, 0), nil
	}
	var n int64
	var truncated bool
	out := &budgetWriter{w: f, budget: &partBudget{member: NodeDebugBytes, bundle: debugBudget}}
	input := ctxReader{ctx, io.LimitReader(r, NodeDebugBytes)}
	if sessionOnly {
		n, err = io.Copy(out, input)
		truncated = size > NodeDebugBytes
	} else {
		n, truncated, err = filterLogWindow(input, out, from, to, NodeDebugBytes)
	}
	if errors.Is(err, errPartBudget) {
		truncated, err = true, nil
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		code := messages.CheckDiagnosticsItemReadFailed
		if isStorageFullError(err) {
			code = messages.CheckDiagnosticsItemStageFailed
		}
		return failedItem(name, code, err, n), nil
	}
	if n == 0 && truncated {
		_ = os.Remove(local)
		return skippedItem(name, messages.CheckDiagnosticsExportLimit), nil
	}
	return collectedItem(name, n, truncated), &stagedEntry{name: name, path: local}
}

// Session log closing records can take the existing file past its recording
// allowance. Keep its newest complete lines without copying it to staging.
func localSessionLog(ctx context.Context, name, p string, budget *atomic.Int64, add addBundleItem) {
	info, err := regularInfo(p)
	if err != nil {
		add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
		return
	}
	left := budget.Load()
	size := info.Size()
	if size <= left {
		budget.Add(-size)
		add(collectedItem(name, size, false), &stagedEntry{name: name, path: p})
		return
	}
	f, err := os.Open(p)
	if err != nil {
		add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
		return
	}
	defer f.Close()
	offset := size - left
	// Include the preceding byte so a line beginning exactly at offset is kept.
	part := io.NewSectionReader(f, offset-1, left+1)
	r := bufio.NewReader(ctxReader{ctx, part})
	offset--
	for {
		line, err := r.ReadSlice('\n')
		offset += int64(len(line))
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
			return
		}
		break
	}
	kept := size - offset
	budget.Add(-kept)
	add(collectedItem(name, kept, true), &stagedEntry{name: name, path: p, offset: offset})
}

type sessionRequest struct {
	deployment     uint
	id, name, path string
}

func (m *Manager) sessionRequests(ctx context.Context, s DebugSession, want func(uint) bool, from, to time.Time, visit func(sessionRequest)) error {
	dir := filepath.Join(m.DebugDir(), s.ID, "requests")
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("invalid requests directory in session %s", s.ID)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	whole := !s.StartedAt.Before(from) && !sessionEnd(s).After(to)
	legacy := map[uint]map[string]sessionRequest{}
	for _, e := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		prefix, id, ok := strings.Cut(name, "-")
		id, ext := strings.CutSuffix(id, ".jsonl")
		if !ok || !ext || id == "" || !e.Type().IsRegular() {
			continue
		}
		dep, err := strconv.ParseUint(prefix, 10, strconv.IntSize)
		if err != nil || dep == 0 || !slices.Contains(s.DeploymentIDs, uint(dep)) || (want != nil && !want(uint(dep))) {
			continue
		}
		req := sessionRequest{uint(dep), id, name, filepath.Join(dir, name)}
		// New files begin with a short capture_start record before the
		// potentially very large request body. Never load the body for scope.
		f, err := os.Open(req.path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		reader := bufio.NewReaderSize(f, 512)
		line, readErr := reader.ReadSlice('\n')
		info, statErr := f.Stat()
		_ = f.Close()
		if statErr != nil {
			return statErr
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, bufio.ErrBufferFull) {
			return readErr
		}
		if info.Size() == 0 {
			continue
		}
		var stamp struct {
			T  string    `json:"t"`
			At time.Time `json:"at"`
		}
		if json.Unmarshal(line, &stamp) == nil && stamp.T == "capture_start" {
			if info.Size() > int64(len(line)) && !stamp.At.IsZero() && !stamp.At.Before(from) && !stamp.At.After(to) {
				visit(req)
			}
			continue
		}
		// All legacy requests were opened within their parent session.
		if whole {
			visit(req)
			continue
		}
		if legacy[uint(dep)] == nil {
			legacy[uint(dep)] = map[string]sessionRequest{}
		}
		legacy[uint(dep)][id] = req
	}
	source, ok := m.sources.(interface {
		LegacyRequestIDs(context.Context, uint, time.Time, time.Time, map[string]bool) (map[string]bool, error)
	})
	if !ok {
		return nil
	}
	for dep, requests := range legacy {
		if want != nil && !want(dep) {
			continue
		}
		candidates := make(map[string]bool, len(requests))
		for id := range requests {
			candidates[id] = true
		}
		lower, upper := from, to
		if lower.Before(s.StartedAt) {
			lower = s.StartedAt
		}
		if upper.After(sessionEnd(s)) {
			upper = sessionEnd(s)
		}
		matched, err := source.LegacyRequestIDs(ctx, dep, lower, upper, candidates)
		if err != nil {
			return err
		}
		for id := range matched {
			if req, ok := requests[id]; ok {
				visit(req)
			}
		}
	}
	return nil
}

// RequestDeployments returns only deployments with retained raw exchanges in
// the export window, using the same selection as the actual archive.
func (m *Manager) RequestDeployments(ctx context.Context, from, to time.Time) ([]uint, error) {
	set := map[uint]bool{}
	for _, s := range m.sessionsIn(from, to) {
		if err := m.sessionRequests(ctx, s, func(id uint) bool { return !set[id] }, from, to, func(r sessionRequest) { set[r.deployment] = true }); err != nil {
			return nil, err
		}
	}
	ids := make([]uint, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

// The generic collection's DEBUG payload and a session download's temporary
// node files each share one allowance across every selected source.
var debugExportBytes int64 = 1 << 30

const nodeReadConcurrency = 8

var sessionNodeReadTimeout = 5 * time.Minute

// ReclaimSessionDownloads removes node copies left by an interrupted server.
// The online server calls it at startup, before accepting downloads.
func (m *Manager) ReclaimSessionDownloads() error {
	dirs, err := os.ReadDir(m.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if d.IsDir() && strings.HasPrefix(d.Name(), "session-download-") {
			if err := os.RemoveAll(filepath.Join(m.dir, d.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// SessionArchive streams a completed session. Only remote node parts are
// staged on disk; the potentially much larger server files are read in place.
type SessionArchive struct {
	session   DebugSession
	items     []BundleItem
	entries   []stagedEntry
	dir       string
	release   func()
	closeOnce sync.Once
	closeErr  error
}

func (a *SessionArchive) SessionID() string { return a.session.ID }

func (a *SessionArchive) Write(ctx context.Context, w io.Writer) error {
	manifest := struct {
		DebugSession
		Items []BundleItem `json:"items"`
	}{a.session, a.items}
	return writeArchive(ctx, w, "gpuworks-debug-session-"+a.session.ID+"/", manifest, a.entries, *a.session.EndedAt)
}

func (a *SessionArchive) Close() error {
	a.closeOnce.Do(func() {
		a.closeErr = os.RemoveAll(a.dir)
		a.release()
	})
	return a.closeErr
}

func (s DebugSession) downloadableAt(now time.Time) bool {
	return !s.Open && s.EndedAt != nil && s.EndedAt.Add(SessionKeep).After(now)
}

func (m *Manager) OpenSessionArchive(ctx context.Context, id string) (*SessionArchive, error) {
	s, err := m.readSession(id)
	if err != nil {
		return nil, err
	}
	if !s.downloadableAt(m.now()) {
		return nil, os.ErrNotExist
	}
	if !m.downloadMu.TryLock() {
		return nil, messages.NewProductError(messages.ErrorDebugSessionDownloadBusy, "another debug session download is in progress", nil)
	}
	work, err := os.MkdirTemp(m.dir, "session-download-")
	if err != nil {
		m.downloadMu.Unlock()
		return nil, classifyStorageError(m.dir, err)
	}
	a := &SessionArchive{session: s, dir: work, release: m.downloadMu.Unlock}
	var serverBudget, nodeBudget atomic.Int64
	serverLimit := s.MaxBytes
	if serverLimit <= 0 || serverLimit > MaxDebugBytes {
		serverLimit = MaxDebugBytes
	}
	serverBudget.Store(serverLimit)
	nodeBudget.Store(debugExportBytes)

	var mu sync.Mutex
	add := func(item BundleItem, e *stagedEntry) {
		mu.Lock()
		defer mu.Unlock()
		a.items = append(a.items, item)
		if e != nil {
			e.bytes = item.Bytes
			a.entries = append(a.entries, *e)
		}
	}
	prefix := "debug/" + id + "/"
	localSessionLog(ctx, prefix+"server.log", filepath.Join(m.DebugDir(), id, "server.log"), &serverBudget, add)
	err = m.sessionRequests(ctx, s, nil, s.StartedAt, *s.EndedAt, func(r sessionRequest) { localEntry(prefix+"requests/"+r.name, r.path, &serverBudget, add) })
	if err != nil {
		_ = a.Close()
		return nil, err
	}
	nodeCtx, cancel := context.WithTimeout(ctx, sessionNodeReadTimeout)
	defer cancel()
	slots := make(chan struct{}, nodeReadConcurrency)
	var workers sync.WaitGroup
	asked := map[string]bool{}
	for _, node := range s.Nodes {
		if node.State != "collecting" || !validID(node.UUID) || asked[node.UUID] {
			continue
		}
		name := "nodes/" + node.UUID + "/debug/" + id + ".log"
		if m.nodes == nil || !m.nodes.Online(node.UUID) {
			add(skippedItem(name, messages.CheckDiagnosticsNodeOffline), nil)
			continue
		}
		if m.sources == nil {
			add(skippedItem(name, messages.CheckDiagnosticsAgentUnsupported), nil)
			continue
		}
		if len(asked) >= MaxBundleNodes {
			add(skippedItem(name, messages.CheckDiagnosticsExportLimit), nil)
			continue
		}
		asked[node.UUID] = true
		workers.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-nodeCtx.Done():
			}
			if err := nodeCtx.Err(); err != nil {
				add(failedItem(name, messages.CheckDiagnosticsItemReadFailed, err, 0), nil)
				return
			}
			if nodeBudget.Load() == 0 {
				add(skippedItem(name, messages.CheckDiagnosticsExportLimit), nil)
				return
			}
			m.collectNode(nodeCtx, node.UUID, []string{id}, s.StartedAt, *s.EndedAt, work, true, &nodeBudget, add)
		})
	}
	workers.Wait()
	slices.SortFunc(a.items, func(x, y BundleItem) int { return strings.Compare(x.Path, y.Path) })
	slices.SortFunc(a.entries, func(x, y stagedEntry) int { return strings.Compare(x.name, y.name) })
	if err := ctx.Err(); err != nil {
		_ = a.Close()
		return nil, err
	}
	return a, nil
}
