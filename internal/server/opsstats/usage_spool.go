package opsstats

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/server/rollup"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

const (
	usageSpoolDirName      = "usage-spool"
	usageSpoolHeaderSize   = 8
	usageSpoolRecordSize   = 64
	usageSpoolVersion      = 1
	usageSpoolRecordTag    = 0xA1
	usageSpoolFlagUsage    = 1 << 0
	usageSpoolFlagReason   = 1 << 1
	usageSpoolFlagCache    = 1 << 2
	usageSpoolErrLogWindow = time.Minute
	// usageSpoolMaxBytes and usageSpoolMaxFiles bound on-disk spool growth
	// during prolonged DB outages so the spool cannot fill the host disk.
	usageSpoolMaxBytes int64 = 256 << 20 // 256 MiB
	usageSpoolMaxFiles       = 256
)

var (
	usageSpoolMagic           = [4]byte{'G', 'W', 'U', 'S'}
	errUnsupportedSpoolHeader = errors.New("unsupported usage spool header")
	errUsageSpoolCapReached   = errors.New("usage spool size or file limit reached")
)

// sealedSpoolFile tracks one segment sealed for a FlushUsage attempt.
// When renamed is false, os.Rename failed and flushing == active (the
// segment stayed at its active path) so commit still deletes it and rollback
// restores it without duplicating or leaking it.
type sealedSpoolFile struct {
	flushing string
	active   string
	renamed  bool
}

// detachedSpool holds the active segment and rolled-back paths detached under
// Service.usageGate.Lock() with zero filesystem syscalls; Close and os.Rename
// run afterwards outside usageGate.
type detachedSpool struct {
	file       *os.File
	path       string
	rolledBack []string
}

// usageSpool persists each finished request's token usage delta into a
// member-local append-only binary log under <DataDir>/usage-spool/ before
// the periodic minute FlushTokenUsage commits it to the main database
// (GWKS-1276). Writes go straight to the OS page cache without per-request
// fsync (preserving the gateway hot-path budget) so a process crash (SIGKILL,
// OOM, panic) loses zero completed requests; on restart, leftover segments
// are replayed idempotently through FlushTokenUsage using metering_writers'
// monotonic last_flush_ms stamps.
type usageSpool struct {
	dir      string
	writer   string
	maxBytes int64
	maxFiles int
	rename   func(oldpath, newpath string) error

	// activeMu guards activeFile, activePath, seq, rolledBack, curBytes,
	// curFiles, writeBuf, log, now, and lastErrLog. Callers that partition
	// active records with rollup.Requests.TakeUsage hold Service.usageGate
	// (RLock for Append, Lock for DetachActive).
	activeMu   sync.Mutex
	activeFile *os.File
	activePath string
	seq        uint64
	rolledBack []string
	curBytes   int64
	curFiles   int
	writeBuf   [usageSpoolRecordSize]byte
	log        *slog.Logger
	now        func() time.Time
	lastErrLog time.Time

	// recoverMu guards toRecover, snapshotted once when the spool opens so
	// recovery only touches segments left by earlier process runs.
	recoverMu  sync.Mutex
	toRecover  []string
	hasPending atomic.Bool
}

func openUsageSpool(dir, writer string, log *slog.Logger, now func() time.Time) (*usageSpool, error) {
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	sp := &usageSpool{
		dir:      dir,
		writer:   writer,
		maxBytes: usageSpoolMaxBytes,
		maxFiles: usageSpoolMaxFiles,
		rename:   os.Rename,
		log:      log,
		now:      now,
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return sp, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read usage spool dir: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		_, _, isActive := parseActiveSpoolName(name)
		_, _, _, _, isFlushing := parseFlushingSpoolName(name)
		if !isActive && !isFlushing {
			continue
		}
		sp.toRecover = append(sp.toRecover, filepath.Join(dir, name))
		sp.curFiles++
		if info, infoErr := e.Info(); infoErr == nil {
			sp.curBytes += info.Size()
		}
	}
	slices.Sort(sp.toRecover)
	sp.hasPending.Store(len(sp.toRecover) > 0)
	return sp, nil
}

func (sp *usageSpool) setLogger(log *slog.Logger) {
	if log == nil {
		return
	}
	sp.activeMu.Lock()
	sp.log = log
	sp.activeMu.Unlock()
}

func (sp *usageSpool) setClock(now func() time.Time) {
	if now == nil {
		return
	}
	sp.activeMu.Lock()
	sp.now = now
	sp.activeMu.Unlock()
}

// HasPendingRecovery reports whether leftover segments from an earlier
// process run have not finished replaying yet.
func (sp *usageSpool) HasPendingRecovery() bool {
	return sp != nil && sp.hasPending.Load()
}

// Append writes one finished request's token usage record to the active spool
// segment. Failures or cap limits are logged (rate-limited) and never block
// or fail the gateway request path.
func (sp *usageSpool) Append(rec uxrecord.Request) {
	sp.activeMu.Lock()
	defer sp.activeMu.Unlock()
	if sp.activeFile != nil && sp.curBytes+usageSpoolRecordSize > sp.maxBytes {
		sp.warnLocked("usage spool cap reached; skipping disk write until flushed", errUsageSpoolCapReached)
		return
	}
	if err := sp.ensureActiveLocked(); err != nil {
		sp.warnLocked("open usage spool segment failed", err)
		return
	}
	encodeUsageRecord(&sp.writeBuf, rec)
	n, err := sp.activeFile.Write(sp.writeBuf[:])
	if n > 0 {
		sp.curBytes += int64(n)
	}
	if err != nil {
		sp.warnLocked("append usage spool record failed", err)
		if n > 0 && n < usageSpoolRecordSize {
			// A partial record breaks 64-byte alignment for subsequent writes
			// on this segment; rotate it into rolledBack so the next Append
			// opens a clean segment and recovery discards only this torn tail.
			_ = sp.activeFile.Close()
			sp.rolledBack = append(sp.rolledBack, sp.activePath)
			sp.activeFile = nil
			sp.activePath = ""
		}
	}
}

func (sp *usageSpool) warnLocked(msg string, err error) {
	now := sp.now()
	if !sp.lastErrLog.IsZero() && now.Sub(sp.lastErrLog) < usageSpoolErrLogWindow {
		return
	}
	sp.lastErrLog = now
	sp.log.Warn(msg, "err", err)
}

func (sp *usageSpool) warn(msg string, err error) {
	sp.activeMu.Lock()
	sp.warnLocked(msg, err)
	sp.activeMu.Unlock()
}

func (sp *usageSpool) ensureActiveLocked() error {
	if sp.activeFile != nil {
		return nil
	}
	if sp.curFiles >= sp.maxFiles || sp.curBytes+usageSpoolHeaderSize+usageSpoolRecordSize > sp.maxBytes {
		return errUsageSpoolCapReached
	}
	if err := os.MkdirAll(sp.dir, 0o700); err != nil {
		return err
	}
	sp.seq++
	path := filepath.Join(sp.dir, formatActiveSpoolName(sp.writer, sp.seq))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	var hdr [usageSpoolHeaderSize]byte
	copy(hdr[0:4], usageSpoolMagic[:])
	hdr[4] = usageSpoolVersion
	if _, err := f.Write(hdr[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	sp.activeFile = f
	sp.activePath = path
	sp.curFiles++
	sp.curBytes += usageSpoolHeaderSize
	return nil
}

// DetachActive atomically detaches the active segment handle and any
// previously rolled-back paths without performing any filesystem I/O.
// Must be called under Service.usageGate.Lock() right beside
// rollup.Requests.TakeUsage so the spool and the in-memory delta partition
// requests identically without blocking concurrent ObserveRequest calls on
// disk syscalls.
func (sp *usageSpool) DetachActive() detachedSpool {
	sp.activeMu.Lock()
	d := detachedSpool{
		file:       sp.activeFile,
		path:       sp.activePath,
		rolledBack: sp.rolledBack,
	}
	sp.activeFile = nil
	sp.activePath = ""
	sp.rolledBack = nil
	sp.activeMu.Unlock()
	return d
}

// SealDetached closes the detached active file and renames every detached
// active segment to a flushing segment tagged with stamp and rowSeen.
// Runs outside Service.usageGate (serialized by tokenWriter.mu).
func (sp *usageSpool) SealDetached(d detachedSpool, stamp int64, rowSeen bool) []sealedSpoolFile {
	if d.file == nil && len(d.rolledBack) == 0 {
		return nil
	}
	var candidates []string
	if len(d.rolledBack) > 0 {
		candidates = append(candidates, d.rolledBack...)
	}
	if d.file != nil {
		if err := d.file.Close(); err != nil {
			sp.warn("close usage spool segment failed", err)
		}
		candidates = append(candidates, d.path)
	}
	sealed := make([]sealedSpoolFile, 0, len(candidates))
	for _, orig := range candidates {
		_, seq, ok := parseActiveSpoolName(filepath.Base(orig))
		if !ok {
			sp.activeMu.Lock()
			sp.seq++
			seq = sp.seq
			sp.activeMu.Unlock()
		}
		dst := filepath.Join(sp.dir, formatFlushingSpoolName(sp.writer, stamp, rowSeen, seq))
		if err := sp.rename(orig, dst); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			sp.warn("seal usage spool segment failed", err)
			// Keep orig tracked in sealed (renamed: false) rather than
			// returning it to rolledBack immediately, so commit still removes
			// it and rollback restores it without double-counting or leaking.
			sealed = append(sealed, sealedSpoolFile{flushing: orig, active: orig, renamed: false})
			continue
		}
		sealed = append(sealed, sealedSpoolFile{flushing: dst, active: orig, renamed: true})
	}
	return sealed
}

// Unseal returns sealed segments back to the active set after a token write
// failed with ErrTokenWriteRolledBack (certainly did not commit).
func (sp *usageSpool) Unseal(files []sealedSpoolFile) {
	if len(files) == 0 {
		return
	}
	var restored []string
	for _, sf := range files {
		if sf.renamed {
			if err := sp.rename(sf.flushing, sf.active); err != nil {
				if !errors.Is(err, os.ErrNotExist) {
					sp.warn("unseal usage spool segment failed", err)
				}
				continue
			}
		}
		restored = append(restored, sf.active)
	}
	if len(restored) > 0 {
		sp.activeMu.Lock()
		sp.rolledBack = append(sp.rolledBack, restored...)
		sp.activeMu.Unlock()
	}
}

// RemoveFiles removes committed or obsolete spool segments and updates the
// spool's tracked byte and file counts.
func (sp *usageSpool) RemoveFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	var removedBytes int64
	var removedFiles int
	for _, p := range paths {
		var sz int64
		if info, err := os.Stat(p); err == nil {
			sz = info.Size()
		}
		if err := os.Remove(p); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				sp.warn("remove committed usage spool segment failed", err)
			}
			continue
		}
		removedBytes += sz
		removedFiles++
	}
	if removedFiles > 0 {
		sp.activeMu.Lock()
		sp.curBytes = max(sp.curBytes-removedBytes, 0)
		sp.curFiles = max(sp.curFiles-removedFiles, 0)
		sp.activeMu.Unlock()
	}
}

// Close closes the open active segment on graceful shutdown. A segment that
// holds only the header (no records) is removed; any segment with unflushed
// records stays on disk for recovery on the next start.
func (sp *usageSpool) Close() {
	sp.activeMu.Lock()
	if sp.activeFile == nil {
		sp.activeMu.Unlock()
		return
	}
	path := sp.activePath
	_ = sp.activeFile.Close()
	sp.activeFile = nil
	sp.activePath = ""
	sp.activeMu.Unlock()

	if info, err := os.Stat(path); err == nil && info.Size() <= usageSpoolHeaderSize {
		sp.RemoveFiles([]string{path})
	}
}

func formatActiveSpoolName(writer string, seq uint64) string {
	return fmt.Sprintf("active-%s-%d.log", writer, seq)
}

func formatFlushingSpoolName(writer string, stamp int64, rowSeen bool, seq uint64) string {
	seen := 0
	if rowSeen {
		seen = 1
	}
	return fmt.Sprintf("flushing-%s-%d-%d-%d.log", writer, stamp, seen, seq)
}

func parseActiveSpoolName(name string) (writer string, seq uint64, ok bool) {
	if !strings.HasPrefix(name, "active-") || !strings.HasSuffix(name, ".log") {
		return "", 0, false
	}
	body := strings.TrimSuffix(strings.TrimPrefix(name, "active-"), ".log")
	parts := strings.Split(body, "-")
	if len(parts) != 2 || parts[0] == "" {
		return "", 0, false
	}
	s, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return parts[0], s, true
}

func parseFlushingSpoolName(name string) (writer string, stamp int64, rowSeen bool, seq uint64, ok bool) {
	if !strings.HasPrefix(name, "flushing-") || !strings.HasSuffix(name, ".log") {
		return "", 0, false, 0, false
	}
	body := strings.TrimSuffix(strings.TrimPrefix(name, "flushing-"), ".log")
	parts := strings.Split(body, "-")
	if len(parts) != 4 || parts[0] == "" {
		return "", 0, false, 0, false
	}
	st, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", 0, false, 0, false
	}
	if parts[2] != "0" && parts[2] != "1" {
		return "", 0, false, 0, false
	}
	s, err := strconv.ParseUint(parts[3], 10, 64)
	if err != nil {
		return "", 0, false, 0, false
	}
	return parts[0], st, parts[2] == "1", s, true
}

func nonNegative32(v int32) int32 {
	if v < 0 {
		return 0
	}
	return v
}

func encodeUsageRecord(dst *[usageSpoolRecordSize]byte, rec uxrecord.Request) {
	endMS := rec.ReceivedMS
	if rec.EndMS > 0 {
		endMS += int64(rec.EndMS)
	}
	hour := rollup.HourOfMS(endMS)
	var flags byte
	var prompt, completion, reasoning, cached int32
	if rec.Usage {
		flags |= usageSpoolFlagUsage
		prompt = nonNegative32(rec.PromptTokens)
		completion = nonNegative32(rec.CompletionTokens)
		if rec.ReasoningTokens >= 0 {
			flags |= usageSpoolFlagReason
			reasoning = rec.ReasoningTokens
		}
		if rec.CachedTokens >= 0 {
			flags |= usageSpoolFlagCache
			cached = rec.CachedTokens
		}
	}
	dst[0] = usageSpoolRecordTag
	dst[1] = byte(rec.Source)
	dst[2] = flags
	dst[3] = 0
	binary.LittleEndian.PutUint64(dst[4:12], uint64(hour))
	binary.LittleEndian.PutUint64(dst[12:20], uint64(rec.TenantID))
	binary.LittleEndian.PutUint64(dst[20:28], uint64(rec.APIKeyID))
	binary.LittleEndian.PutUint64(dst[28:36], uint64(rec.UserID))
	binary.LittleEndian.PutUint64(dst[36:44], uint64(rec.DeploymentID))
	binary.LittleEndian.PutUint32(dst[44:48], uint32(prompt))
	binary.LittleEndian.PutUint32(dst[48:52], uint32(completion))
	binary.LittleEndian.PutUint32(dst[52:56], uint32(reasoning))
	binary.LittleEndian.PutUint32(dst[56:60], uint32(cached))
	binary.LittleEndian.PutUint32(dst[60:64], crc32.ChecksumIEEE(dst[0:60]))
}

func decodeUsageRecord(src *[usageSpoolRecordSize]byte) (rollup.UsageKey, rollup.Usage, bool) {
	if src[0] != usageSpoolRecordTag {
		return rollup.UsageKey{}, rollup.Usage{}, false
	}
	wantCRC := binary.LittleEndian.Uint32(src[60:64])
	if crc32.ChecksumIEEE(src[0:60]) != wantCRC {
		return rollup.UsageKey{}, rollup.Usage{}, false
	}
	flags := src[2]
	key := rollup.UsageKey{
		HourMS:       int64(binary.LittleEndian.Uint64(src[4:12])),
		TenantID:     uint(binary.LittleEndian.Uint64(src[12:20])),
		APIKeyID:     uint(binary.LittleEndian.Uint64(src[20:28])),
		UserID:       uint(binary.LittleEndian.Uint64(src[28:36])),
		DeploymentID: uint(binary.LittleEndian.Uint64(src[36:44])),
		Source:       uxrecord.Source(src[1]),
	}
	u := rollup.Usage{Requests: 1}
	if flags&usageSpoolFlagUsage == 0 {
		u.NoUsage = 1
		return key, u, true
	}
	prompt := int64(int32(binary.LittleEndian.Uint32(src[44:48])))
	completion := int64(int32(binary.LittleEndian.Uint32(src[48:52])))
	u.PromptTokens = prompt
	u.CompletionTokens = completion
	if flags&usageSpoolFlagReason != 0 {
		u.ReasoningTokens = int64(int32(binary.LittleEndian.Uint32(src[52:56])))
		u.ReasoningReported = 1
	}
	if flags&usageSpoolFlagCache != 0 {
		u.CachedTokens = int64(int32(binary.LittleEndian.Uint32(src[56:60])))
		u.CacheReported = 1
		u.CacheReportedPrompt = prompt
	}
	return key, u, true
}

// readUsageSpoolFile reads every valid checksummed record from path into dst.
// A torn or corrupt tail stops reading cleanly and returns the count of
// skipped trailing bytes so valid earlier records are still recovered.
// Invalid header magic/version returns errUnsupportedSpoolHeader; transient
// OS/I/O errors return the underlying error so callers keep the file for retry.
func readUsageSpoolFile(path string, dst map[rollup.UsageKey]rollup.Usage) (records int64, trailingBytes int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	if info.Size() == 0 {
		return 0, 0, nil
	}
	var hdr [usageSpoolHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, info.Size(), nil
		}
		return 0, 0, err
	}
	if [4]byte(hdr[:4]) != usageSpoolMagic || hdr[4] != usageSpoolVersion {
		return 0, info.Size(), fmt.Errorf("%w in %s", errUnsupportedSpoolHeader, filepath.Base(path))
	}
	var buf [usageSpoolRecordSize]byte
	offset := int64(usageSpoolHeaderSize)
	for {
		n, rerr := io.ReadFull(f, buf[:])
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return records, 0, nil
			}
			if errors.Is(rerr, io.ErrUnexpectedEOF) {
				return records, int64(n), nil
			}
			return records, 0, rerr
		}
		k, u, ok := decodeUsageRecord(&buf)
		if !ok {
			return records, info.Size() - offset, nil
		}
		sum := dst[k]
		sum.Add(u)
		dst[k] = sum
		records++
		offset += usageSpoolRecordSize
	}
}
