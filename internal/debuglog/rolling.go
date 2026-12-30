package debuglog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/logging"
	"gpuworks.ai/gpuworks/internal/proto"
)

const (
	ServerMaxBytes int64 = 100 << 20
	AgentMaxBytes  int64 = 30 << 20
	MaxRetention         = proto.DebugMaxRetentionMinutes * time.Minute
	MaxServerMiB         = 4096
	MaxAgentMiB          = proto.DebugMaxAgentMiB
)

type segmentFile interface {
	io.WriteSeeker
	io.Closer
	Truncate(int64) error
}

type rollingFile struct {
	name          string
	at            time.Time
	first, last   time.Time // record time bounds, unknown for segments loaded on startup
	legacyRequest bool
	size          int64
	file          segmentFile // nil after close or eviction
}

type Rolling struct {
	dir     string
	now     func() time.Time
	enabled atomic.Bool
	queue   logging.RecordQueue

	mu              sync.Mutex
	files           []*rollingFile // oldest first
	current         *rollingFile
	bytes, maxBytes int64
	retention       time.Duration
	policyDirty     bool
	closed          bool
	wake            chan struct{}
	done            chan struct{}
}

// NewRolling resumes retained files and the last local policy if present.
// With enabled=false, writes wait for an authoritative Configure call.
func NewRolling(dir string, enabled bool, maxBytes int64) (*Rolling, error) {
	return openRolling(dir, enabled, maxBytes, time.Now)
}

func openRolling(dir string, enabled bool, maxBytes int64, now func() time.Time) (*Rolling, error) {
	if maxBytes <= 0 {
		return nil, errors.New("rolling DEBUG capacity must be positive")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	r := &Rolling{dir: dir, now: now, maxBytes: maxBytes, retention: MaxRetention, wake: make(chan struct{}, 1), done: make(chan struct{})}
	r.enabled.Store(enabled)
	if err := r.loadPolicy(); err != nil {
		return nil, err
	}
	if !enabled && r.enabled.Load() {
		r.enabled.Store(false)
		r.policyDirty = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		file, ok := parseRollingFile(e.Name())
		if !ok {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return nil, err
		}
		file.size = fi.Size()
		r.files = append(r.files, file)
		r.bytes += chargedBytes(file.size)
	}
	if err := r.pruneLocked(now(), 0); err != nil {
		return nil, err
	}
	r.queue = logging.NewRecordQueue(rollingOutput{r}, "rolling DEBUG")
	go r.sweep()
	return r, nil
}

func parseRollingFile(name string) (*rollingFile, bool) {
	at, tail, ok := strings.Cut(name, ".")
	if !ok || len(at) != 19 {
		return nil, false
	}
	ns, err := strconv.ParseInt(at, 10, 64)
	if err != nil || ns <= 0 {
		return nil, false
	}
	kind, tail, ok := strings.Cut(tail, ".")
	if !ok {
		return nil, false
	}
	f := &rollingFile{name: name, at: time.Unix(0, ns)}
	if kind == "log" && strings.HasSuffix(tail, ".log") {
		return f, true
	}
	if kind != "request" || !strings.HasSuffix(tail, ".jsonl") {
		return nil, false
	}
	id, _, ok := strings.Cut(tail, ".")
	d, err := strconv.ParseUint(id, 10, strconv.IntSize)
	if !ok || err != nil || d == 0 {
		return nil, false
	}
	// Legacy request files count against retention but are never opened for export.
	f.legacyRequest = true
	return f, true
}

func (r *Rolling) newFileLocked(at time.Time) (*rollingFile, error) {
	f, err := os.CreateTemp(r.dir, fmt.Sprintf("%019d.log.*.log", at.UnixNano()))
	if err != nil {
		return nil, err
	}
	part := &rollingFile{name: filepath.Base(f.Name()), at: at, file: f}
	i := sort.Search(len(r.files), func(i int) bool { return r.files[i].at.After(at) })
	r.files = slices.Insert(r.files, i, part)
	r.signal()
	return part, nil
}

func (r *Rolling) closeCurrentLocked() {
	_ = r.current.file.Close()
	r.current.file = nil
	r.current = nil
}

func (r *Rolling) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Charge disk blocks so small segments still count toward capacity.
func chargedBytes(n int64) int64 { return (n + 4095) / 4096 * 4096 }

func growth(part *rollingFile, n int64) int64 {
	if part == nil {
		return chargedBytes(n)
	}
	return chargedBytes(part.size+n) - chargedBytes(part.size)
}

func (r *Rolling) written(part *rollingFile, n int) {
	r.bytes += growth(part, int64(n))
	part.size += int64(n)
}

func (r *Rolling) pruneLocked(now time.Time, additional int64) error {
	for len(r.files) > 0 {
		old := r.files[0]
		if old.at.Add(r.retention).After(now) && r.bytes+additional <= r.maxBytes {
			break
		}
		if err := os.Remove(filepath.Join(r.dir, old.name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		if old.file != nil {
			_ = old.file.Close()
			old.file = nil
		}
		if old == r.current {
			r.current = nil
		}
		r.bytes -= chargedBytes(old.size)
		r.files[0] = nil
		r.files = r.files[1:]
	}
	return nil
}

func (r *Rolling) sweep() {
	defer close(r.done)
	for {
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		now := r.now()
		err := r.pruneLocked(now, 0)
		wait := r.retention
		if len(r.files) > 0 {
			wait = r.files[0].at.Add(r.retention).Sub(now)
		}
		if err != nil || wait <= 0 {
			wait = time.Second
		}
		r.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-r.wake:
			timer.Stop()
		}
	}
}

func (r *Rolling) Enabled() bool { return r != nil && r.enabled.Load() }

func (r *Rolling) Close() {
	r.queue.Close(3 * time.Second)
	r.mu.Lock()
	r.enabled.Store(false)
	r.closed = true
	for _, f := range r.files {
		if f.file != nil {
			_ = f.file.Close()
			f.file = nil
		}
	}
	r.mu.Unlock()
	r.signal()
	<-r.done
}

func newRollingHandler(w io.Writer) slog.Handler {
	return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: rollingAttr})
}

type rollingOutput struct{ r *Rolling }

func (o rollingOutput) Write(p []byte) (int, error) {
	r := o.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || !r.enabled.Load() || chargedBytes(int64(len(p))) > r.maxBytes {
		return len(p), nil
	}
	now := r.now()
	if len(p) > maxDebugLine {
		p = []byte("time=" + now.UTC().Format(time.RFC3339Nano) + " level=DEBUG msg=\"omitted oversized DEBUG record\"\n")
	}
	if r.current != nil && (r.current.size+int64(len(p)) > min(1<<20, r.maxBytes/8) || now.Sub(r.current.at) >= min(time.Minute, r.retention/10)) {
		r.closeCurrentLocked()
	}
	current := r.current
	if err := r.pruneLocked(now, growth(current, int64(len(p)))); err != nil {
		return 0, err
	}
	if current != nil && r.current == nil {
		// Pruning removed the segment that supplied the spare block space.
		if err := r.pruneLocked(now, chargedBytes(int64(len(p)))); err != nil {
			return 0, err
		}
	}
	if r.current == nil {
		f, err := r.newFileLocked(now)
		if err != nil {
			return 0, err
		}
		r.current = f
	}
	part := r.current
	n, err := part.file.Write(p)
	if n > 0 && n < len(p) {
		_, seekErr := part.file.Seek(part.size, io.SeekStart)
		if seekErr == nil && part.file.Truncate(part.size) == nil {
			return 0, err
		}
		// If rollback fails, charge the partial write but never append to it.
		r.closeCurrentLocked()
	}
	if n == len(p) {
		if ts, err := logTimestamp(p); err == nil {
			if part.first.IsZero() || ts.Before(part.first) {
				part.first = ts
			}
			if ts.After(part.last) {
				part.last = ts
			}
		}
	}
	r.written(part, n)
	return n, err
}

func (r *Rolling) flush(ctx context.Context) error {
	select {
	case <-r.queue.Flush():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
