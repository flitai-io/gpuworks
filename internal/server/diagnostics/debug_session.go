// Package diagnostics gathers what a remote supporter needs from an
// installation they cannot log in to: a debug session (the server's and the
// chosen nodes' debug logs, and the chosen deployments' raw requests, for a
// bounded time and size) and a diagnostics collection (logs, debug sessions
// and the related records, packed for download).
package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/hostidentity"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Debug session bounds.
const (
	DefaultDebugDuration = 10 * time.Minute
	MaxDebugDuration     = time.Hour
	DefaultDebugBytes    = int64(10 << 30)
	MaxDebugBytes        = int64(50 << 30)
	// NodeDebugBytes caps one node's session file; the agent enforces it too.
	NodeDebugBytes = int64(200 << 20)
	// RequestCaptureBytes caps one request's recorded exchange.
	RequestCaptureBytes = debuglog.RequestCaptureBytes
	// SessionKeep is how long a session's files stay for collection.
	SessionKeep = 7 * 24 * time.Hour
)

// Nodes is what a debug session needs of the hub.
type Nodes interface {
	CallNode(ctx context.Context, uuid, method string, params any) (json.RawMessage, error)
	Online(uuid string) bool
}

// Records keeps the installation's debug sessions where every member reads
// them (store.DebugSessionRecord): a session is recorded before it starts
// collecting and when it ends, so the term after one that was cut off, on
// whichever member, finds it open and ends it. Nil records nothing (a
// collection made with the server stopped).
type Records interface {
	OpenDebugSession(ctx context.Context, rec SessionRecord) error
	EndDebugSession(ctx context.Context, id string, reason EndReason, at time.Time) error
	// EndOpenDebugSessions ends every session recorded open but keep, and
	// says which.
	EndOpenDebugSessions(ctx context.Context, keep string, reason EndReason, at time.Time) ([]string, error)
	LastDebugSession(ctx context.Context) (SessionRecord, bool, error)
}

// SessionRecord is what Records keeps of a session.
type SessionRecord struct {
	ID        string
	StartedBy string
	StartedAt time.Time
	Until     time.Time
	// Ended is empty while the session is open.
	Ended   EndReason
	EndedAt *time.Time
}

// EndReason is why a debug session ended (DebugSession.Ended). Each value
// is a wire value of the debug session API and has a console text in both
// languages (diagnostics.debug.ended.<value>, TestEveryEndReasonReadsInBothLanguages).
type EndReason string

// The reasons a debug session ends; EndReasons lists them all.
const (
	EndedDeadline  EndReason = "deadline"
	EndedSizeLimit EndReason = "size_limit"
	EndedStopped   EndReason = "stopped"
	// EndedLeaderChange: the leadership term the session ran in ended (a
	// cluster member stopped leading). Its files stay on the member that
	// ran it.
	EndedLeaderChange EndReason = "leader_change"
	// EndedServerStopped: the server that ran it stopped (a single server,
	// whose whole run is one term).
	EndedServerStopped EndReason = "server_stopped"
)

// EndReasons are every EndReason.
var EndReasons = []EndReason{EndedDeadline, EndedSizeLimit, EndedStopped, EndedLeaderChange, EndedServerStopped}

// recordWait bounds a write or read of the records outside a term's own
// limit.
const recordWait = 10 * time.Second

// Scope verifies the deployments and nodes explicitly named by the caller.
type Scope interface {
	UnknownDeployment(ids []uint) (uint, bool)
	UnknownNode(uuids []string) (string, bool)
}

// DebugRequest starts a session. A zero Duration or MaxBytes takes the
// default.
type DebugRequest struct {
	Duration      time.Duration
	MaxBytes      int64
	DeploymentIDs []uint
	NodeUUIDs     []string
	StartedBy     string
	// BindRecords optionally binds caller audit state to Records for this write.
	BindRecords func(Records) Records
}

// DebugSession is a session as it stands; it is also the session's
// manifest, written next to its files (session.json).
type DebugSession struct {
	RecordOnly        bool        `json:"-"`
	DownloadAvailable bool        `json:"-"`
	ID                string      `json:"id"`
	StartedBy         string      `json:"started_by"`
	StartedAt         time.Time   `json:"started_at"`
	Until             time.Time   `json:"until"`
	MaxBytes          int64       `json:"max_bytes"`
	DeploymentIDs     []uint      `json:"deployment_ids"`
	NodeUUIDs         []string    `json:"node_uuids"`
	Nodes             []NodeDebug `json:"nodes"`
	Open              bool        `json:"open"`
	// Ended is why a closed session ended: deadline, size_limit, stopped,
	// leader_change or server_stopped.
	Ended          EndReason  `json:"ended,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	ServerLogBytes int64      `json:"server_log_bytes"`
	RequestBytes   int64      `json:"request_bytes"`
	Requests       int64      `json:"requests"`
}

// NodeDebug is one node's part in a session.
type NodeDebug struct {
	UUID string `json:"uuid"`
	// State is collecting, skipped (offline, or an agent without debug
	// sessions) or failed.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// Manager runs the installation's debug sessions, one at a time.
type Manager struct {
	rolling    *debuglog.Rolling
	background backgroundSettings
	dir        string
	tee        *debuglog.Tee
	nodes      Nodes
	scope      Scope
	log        *slog.Logger
	now        func() time.Time

	sources Sources
	// records keeps the sessions where every member reads them; nil
	// records nothing.
	records Records
	// recordsMu orders a session's opening record after the sweep a term
	// makes as it begins, or the sweep after the record: a sweep that read
	// no session here must not end the record of one that opened since.
	recordsMu sync.Mutex
	// cluster is the control-plane cluster a collection covers; nil on a
	// single server.
	cluster Cluster
	// peers reaches the collections the other members keep; nil on a
	// single server (bundle_peers.go).
	peers BundlePeers
	// hostFacts is this machine's host identity, salted into
	// server/host-identity.json (hostidentity.Local).
	hostFacts func() hostidentity.Facts
	// bundleDir, when set, holds the collections instead of <dir>/bundles.
	bundleDir string
	// fs lets tests inject filesystem errors (e.g., ENOSPC); nil uses os.
	fs *bundleFS

	mu      sync.Mutex
	current *runningSession
	last    *DebugSession
	// bundle is the collection being built, nil when none.
	bundle *runningBundle
	// finishing are the collections whose outcome is decided and not yet
	// written: no longer in the slot, still owned here (finishBundle), and
	// waited for as the term ends (RunTerm).
	finishing map[string]*runningBundle
	// outcomeHook, set only by same-package tests, is told each outcome
	// finishBundle writes, after the slot is free and before the manifest
	// says how the collection ended.
	outcomeHook func(Bundle)
	// term is the leadership term RunTerm holds, nil between terms: a
	// collection runs within it (bundle_term.go).
	term       context.Context
	downloadMu sync.Mutex
	// unsaved are collections whose manifest could not be written (a full
	// disk): kept here so the list still shows them, and why they failed,
	// until a later write of the manifest succeeds.
	unsaved map[string]Bundle
}

type runningSession struct {
	term         context.Context
	cancel       context.CancelFunc
	recorded     atomic.Bool
	started      chan struct{}
	ending       chan struct{}
	finished     chan struct{}
	final        DebugSession
	session      DebugSession
	dir          string
	deployments  map[uint]bool
	requestBytes atomic.Int64
	requests     atomic.Int64
	closed       atomic.Bool
	timer        *time.Timer
}

// NewManager keeps sessions under dir (<data>/diagnostics).
func NewManager(dir string, tee *debuglog.Tee, nodes Nodes, scope Scope, log *slog.Logger) *Manager {
	return &Manager{dir: dir, tee: tee, nodes: nodes, scope: scope, log: log, now: time.Now, hostFacts: hostidentity.Local}
}

// SetRecords keeps the sessions in r as well as in this member's files.
func (m *Manager) SetRecords(r Records) { m.records = r }

// DebugDir is where the sessions' files live.
func (m *Manager) DebugDir() string { return filepath.Join(m.dir, "debug") }

// StartDebug opens a session.
func (m *Manager) StartDebug(ctx context.Context, req DebugRequest) (DebugSession, error) {
	if req.Duration == 0 {
		req.Duration = DefaultDebugDuration
	}
	if req.MaxBytes == 0 {
		req.MaxBytes = DefaultDebugBytes
	}
	if req.Duration < time.Minute || req.Duration > MaxDebugDuration {
		return DebugSession{}, messages.NewProductError(messages.ErrorDebugSessionInvalid, "duration must be 1 minute to 1 hour",
			map[string]any{"field": "duration", "max": int(MaxDebugDuration.Seconds())})
	}
	if req.MaxBytes < 1<<20 || req.MaxBytes > MaxDebugBytes {
		return DebugSession{}, messages.NewProductError(messages.ErrorDebugSessionInvalid, "max_bytes must be 1 MiB to 50 GiB",
			map[string]any{"field": "max_bytes", "max": MaxDebugBytes})
	}
	if id, unknown := m.scope.UnknownDeployment(req.DeploymentIDs); unknown {
		return DebugSession{}, messages.NewProductError(messages.ErrorDiagnosticsScopeUnknown, "no such deployment", map[string]any{"id": fmt.Sprint(id)})
	}
	nodes := sortedUnique(req.NodeUUIDs)
	if len(nodes) > MaxBundleNodes {
		return DebugSession{}, messages.NewProductError(messages.ErrorDebugSessionInvalid, "a debug session collects at most 64 nodes", map[string]any{"field": "nodes", "max": MaxBundleNodes})
	}
	if uuid, unknown := m.scope.UnknownNode(nodes); unknown {
		return DebugSession{}, messages.NewProductError(messages.ErrorDiagnosticsScopeUnknown, "no such node", map[string]any{"id": uuid})
	}

	m.mu.Lock()
	if m.current != nil {
		id := m.current.session.ID
		m.mu.Unlock()
		return DebugSession{}, messages.NewProductError(messages.ErrorDebugSessionOpen, "a debug session is already open", map[string]any{"session": id})
	}
	now := m.now()
	id := now.UTC().Format("20060102-150405") + "-" + auth.NewUUID()[:8]
	rs := &runningSession{started: make(chan struct{}), ending: make(chan struct{}, 1), finished: make(chan struct{}),
		session: DebugSession{ID: id, StartedBy: req.StartedBy, StartedAt: now, Until: now.Add(req.Duration), MaxBytes: req.MaxBytes,
			DeploymentIDs: slices.Clone(req.DeploymentIDs), NodeUUIDs: nodes, Open: true},
		dir:         filepath.Join(m.DebugDir(), id),
		deployments: map[uint]bool{},
	}
	for _, dep := range req.DeploymentIDs {
		rs.deployments[dep] = true
	}
	debuglog.Sweep(m.DebugDir(), SessionKeep, now)
	if err := os.MkdirAll(filepath.Join(rs.dir, "requests"), 0o700); err != nil {
		m.mu.Unlock()
		return DebugSession{}, err
	}
	if err := m.tee.Start(id, filepath.Join(rs.dir, "server.log"), rs.session.Until, req.MaxBytes); err != nil {
		m.mu.Unlock()
		return DebugSession{}, err
	}
	if m.term != nil {
		rs.term, rs.cancel = context.WithDeadline(m.term, rs.session.Until)
	} else {
		rs.term, rs.cancel = context.WithDeadline(context.WithoutCancel(ctx), rs.session.Until)
	}
	m.current = rs
	m.mu.Unlock()
	// Recorded before it collects anything on a node, so a term that is cut
	// off leaves a record the next term ends (RunTerm).
	if m.records != nil {
		recCtx, cancel := context.WithTimeout(rs.term, recordWait)
		records := m.records
		if req.BindRecords != nil {
			records = req.BindRecords(records)
		}
		m.recordsMu.Lock()
		err := records.OpenDebugSession(recCtx, SessionRecord{ID: id, StartedBy: req.StartedBy, StartedAt: now, Until: rs.session.Until})
		m.recordsMu.Unlock()
		cancel()
		if err != nil {
			rs.closed.Store(true)
			rs.cancel()
			m.tee.Stop(id)
			m.mu.Lock()
			if m.current == rs {
				m.current = nil
			}
			close(rs.started)
			close(rs.finished)
			m.mu.Unlock()
			_ = os.RemoveAll(rs.dir)
			return DebugSession{}, fmt.Errorf("record the debug session: %w", err)
		}
	}

	rs.recorded.Store(true)
	reports := m.startNodes(rs.term, id, rs.session.Until, nodes)
	m.mu.Lock()
	rs.session.Nodes = reports
	rs.timer = time.AfterFunc(rs.session.Until.Sub(m.now()), func() { m.endWithin(rs, EndedDeadline) })
	out := m.snapshotLocked(rs)
	m.mu.Unlock()
	m.log.Warn("debug session started", "session", id, "by", req.StartedBy, "until", rs.session.Until.UTC().Format(time.RFC3339),
		"max_bytes", req.MaxBytes, "deployments", fmt.Sprint(req.DeploymentIDs), "nodes", strings.Join(nodes, ","))
	m.writeManifest(rs.dir, out)
	close(rs.started)
	switch rs.term.Err() {
	case context.DeadlineExceeded:
		return m.endWithin(rs, EndedDeadline), nil
	case context.Canceled:
		return m.endWithin(rs, m.termEndReason()), nil
	}
	go m.watchBudget(rs)
	return out, nil
}

// startNodes asks each node to open its side, a few at a time. When term is
// set, ending the leadership term cancels in-flight RPCs immediately so member
// shutdown is never stalled by an unresponsive node.
func (m *Manager) startNodes(ctx context.Context, id string, until time.Time, uuids []string) []NodeDebug {
	out := make([]NodeDebug, len(uuids))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, uuid := range uuids {
		out[i] = NodeDebug{UUID: uuid}
		if !m.nodes.Online(uuid) {
			out[i].State, out[i].Reason = "skipped", "offline"
			continue
		}
		wg.Add(1)
		go func(i int, uuid string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
			}
			if err := ctx.Err(); err != nil {
				out[i].State, out[i].Reason = "failed", err.Error()
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			_, err := m.nodes.CallNode(callCtx, uuid, proto.RPCDebugStart, proto.DebugStartParams{SessionID: id, UntilMS: until.UnixMilli(), MaxBytes: NodeDebugBytes})
			switch {
			case err == nil:
				out[i].State = "collecting"
			case errors.Is(err, proto.ErrRPCUnknownMethod):
				out[i].State, out[i].Reason = "skipped", "unsupported"
			default:
				out[i].State, out[i].Reason = "failed", err.Error()
			}
		}(i, uuid)
	}
	wg.Wait()
	return out
}

// StopDebug ends the open session; ok is false when none is open.
func (m *Manager) StopDebug() (DebugSession, bool) {
	m.mu.Lock()
	rs := m.current
	m.mu.Unlock()
	if rs == nil {
		return DebugSession{}, false
	}
	out := m.endWithin(rs, EndedStopped)
	return out, out.ID != ""
}

func (m *Manager) snapshotLocked(rs *runningSession) DebugSession {
	out := rs.session
	out.Nodes = slices.Clone(rs.session.Nodes)
	out.RequestBytes, out.Requests = rs.requestBytes.Load(), rs.requests.Load()
	if st, ok := m.tee.Status(); ok && st.ID == rs.session.ID {
		out.ServerLogBytes = st.Written
	}
	return out
}

// endWithin ends rs, with its nodes' stop calls and its record's write
// bounded by recordWait.
func (m *Manager) endWithin(rs *runningSession, reason EndReason) DebugSession {
	<-rs.started
	ctx, cancel := context.WithTimeout(context.Background(), recordWait)
	defer cancel()
	return m.end(ctx, rs, reason)
}

// end closes rs once, whatever ended it; ctx bounds the nodes' stop calls
// and the record's write.
func (m *Manager) end(ctx context.Context, rs *runningSession, reason EndReason) DebugSession {
	if rs.term.Err() != nil {
		m.tee.Stop(rs.session.ID)
	}
	if !rs.claimEnd(ctx) {
		return rs.waitFinal(ctx)
	}
	return m.finishSession(ctx, rs, reason, m.now(), m.records)
}

func (m *Manager) finishSession(ctx context.Context, rs *runningSession, reason EndReason, ended time.Time, records Records) DebugSession {
	rs.closed.Store(true)
	rs.cancel()
	m.mu.Lock()
	timer := rs.timer
	rs.timer = nil
	nodes := slices.Clone(rs.session.Nodes)
	m.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	m.tee.Stop(rs.session.ID)
	// The record first: the nodes' stop calls are a courtesy (a node ends
	// its side at the deadline anyway), the record is what another member
	// reads.
	if records != nil {
		if err := records.EndDebugSession(ctx, rs.session.ID, reason, ended); err != nil {
			// The next term ends it, recorded open.
			m.log.Warn("debug session end not recorded", "session", rs.session.ID, "err", err)
		}
	}
	var wg sync.WaitGroup
	for _, node := range nodes {
		if node.State != "collecting" {
			continue
		}
		wg.Add(1)
		go func(uuid string) {
			defer wg.Done()
			callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			// A node that cannot be reached ends its side at the deadline.
			_, _ = m.nodes.CallNode(callCtx, uuid, proto.RPCDebugStop, proto.DebugStopParams{SessionID: rs.session.ID})
		}(node.UUID)
	}
	wg.Wait()
	m.mu.Lock()
	out := m.snapshotLocked(rs)
	out.Open, out.Ended, out.EndedAt = false, reason, &ended
	m.mu.Unlock()
	m.writeManifest(rs.dir, out)
	disk, err := m.readSession(out.ID)
	out.DownloadAvailable = err == nil && disk.downloadableAt(m.now())
	m.mu.Lock()
	if m.current == rs {
		m.current = nil
	}
	m.last = &out
	rs.final = out
	close(rs.finished)
	m.mu.Unlock()
	m.log.Warn("debug session ended", "session", out.ID, "reason", reason, "server_log_bytes", out.ServerLogBytes,
		"request_bytes", out.RequestBytes, "requests", out.Requests)
	return out
}

func (m *Manager) writeManifest(dir string, s DebugSession) {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	tmp := filepath.Join(dir, "session.json.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(dir, "session.json"))
	}
}

// overBudget ends the session once its server log and recorded requests
// together reach its size.
func (m *Manager) overBudget(rs *runningSession) bool {
	used := rs.requestBytes.Load()
	if st, ok := m.tee.Status(); ok && st.ID == rs.session.ID {
		used += st.Written
		if !st.Open && st.Ended == string(EndedSizeLimit) {
			return true
		}
	}
	return used >= rs.session.MaxBytes
}

// watchBudget ends rs when its server log alone fills it: request writes
// check the budget themselves, but a session may record no requests.
func (m *Manager) watchBudget(rs *runningSession) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if rs.closed.Load() {
			return
		}
		if m.overBudget(rs) {
			m.endWithin(rs, EndedSizeLimit)
			return
		}
	}
}

// Begin is the gateway's request recorder (proxy.RequestRecorder): a
// session records the requests of the deployments it names.
func (m *Manager) Begin(deploymentID uint, requestID string) io.WriteCloser {
	m.mu.Lock()
	rs := m.current
	m.mu.Unlock()
	if rs == nil || !rs.recorded.Load() || rs.term.Err() != nil || rs.closed.Load() || !rs.deployments[deploymentID] {
		return nil
	}
	started := m.now()
	if len(rs.ending) != 0 {
		return nil
	}
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '_'
		}
		return r
	}, requestID)
	f, err := os.OpenFile(filepath.Join(rs.dir, "requests", fmt.Sprintf("%d-%s.jsonl", deploymentID, name)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil
	}
	rs.requests.Add(1)
	w := &requestFile{m: m, rs: rs, f: f, left: RequestCaptureBytes}
	_, _ = fmt.Fprintf(w, "{\"t\":\"capture_start\",\"at\":%q}\n", started.UTC().Format(time.RFC3339Nano))
	return w
}

// requestFile is one recorded exchange: bounded by RequestCaptureBytes and by
// the session's total, which it charges.
type requestFile struct {
	m         *Manager
	rs        *runningSession
	f         *os.File
	mu        sync.Mutex
	left      int64
	truncated bool
}

var errSessionOver = errors.New("debug session over")

func (w *requestFile) Write(p []byte) (int, error) {
	n, err := w.appendRecord(int64(len(p)), func(dst io.Writer) (int64, error) { n, err := dst.Write(p); return int64(n), err })
	return int(n), err
}

func (w *requestFile) WriteRecord(src io.ReaderAt, size int64) (int64, error) {
	return w.appendRecord(size, func(dst io.Writer) (int64, error) { return io.CopyN(dst, io.NewSectionReader(src, 0, size), size) })
}

func (w *requestFile) appendRecord(size int64, emit func(io.Writer) (int64, error)) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.rs.term.Err() != nil || w.rs.closed.Load() {
		return 0, errSessionOver
	}
	if size > w.left {
		if !w.truncated {
			w.truncated = true
			marker := []byte(`{"t":"truncated","reason":"request_limit"}` + "\n")
			n, _ := w.f.Write(marker)
			w.rs.requestBytes.Add(int64(n))
		}
		return size, nil
	}
	n, err := emit(w.f)
	w.left -= int64(n)
	w.rs.requestBytes.Add(int64(n))
	if w.m.overBudget(w.rs) {
		go w.m.endWithin(w.rs, EndedSizeLimit)
	}
	return n, err
}

func (w *requestFile) Close() error { return w.f.Close() }
