//go:build linux && dqlite

package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/memberdata"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const (
	baselineExportDirName        = "baseline-exports"
	baselinePageSize             = 10000
	baselineMaxFileBytes   int64 = 512 << 20
	baselineMaxTotalBytes  int64 = 1 << 30
	baselineIdleTTL              = 10 * time.Minute
	baselineMaxPerKey            = 1
	baselineMaxPerMember         = 2
	baselineRetryAfter           = time.Second
	baselineManifestClass        = "material-manifest"
)

type baselineSession struct {
	key        string
	readPoint  string
	filePath   string
	fileBytes  int64
	totalBytes int64
	itemCount  int
	lastRead   time.Time
}

type baselineSessionStore struct {
	mu            sync.Mutex
	dir           string
	sessions      map[string]*baselineSession
	inFlightByKey map[string]int
	inFlightTotal int
	totalFileSize int64
	maxFileBytes  int64
	maxTotalBytes int64
	pageSize      int
	idleTTL       time.Duration
	now           func() time.Time
}

func newBaselineSessionStore(dataDir string) *baselineSessionStore {
	dir := ""
	if dataDir != "" {
		dir = filepath.Join(dataDir, baselineExportDirName)
		_ = os.RemoveAll(dir)
	}
	return &baselineSessionStore{
		dir:           dir,
		sessions:      make(map[string]*baselineSession),
		inFlightByKey: make(map[string]int),
		maxFileBytes:  baselineMaxFileBytes,
		maxTotalBytes: baselineMaxTotalBytes,
		pageSize:      baselinePageSize,
		idleTTL:       baselineIdleTTL,
		now:           func() time.Time { return time.Now().UTC() },
	}
}

func (s *baselineSessionStore) acquire(key string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlightByKey[key] >= baselineMaxPerKey || s.inFlightTotal >= baselineMaxPerMember {
		return nil, false
	}
	s.inFlightByKey[key]++
	s.inFlightTotal++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.inFlightByKey[key]--; s.inFlightByKey[key] <= 0 {
			delete(s.inFlightByKey, key)
		}
		if s.inFlightTotal > 0 {
			s.inFlightTotal--
		}
	}, true
}

func (s *baselineSessionStore) sweepExpiredLocked(now time.Time) {
	for k, sess := range s.sessions {
		if now.Sub(sess.lastRead) > s.idleTTL {
			s.deleteLocked(k, sess)
		}
	}
}

func (s *baselineSessionStore) deleteLocked(key string, sess *baselineSession) {
	if sess == nil {
		return
	}
	_ = os.Remove(sess.filePath)
	s.totalFileSize -= sess.fileBytes
	if s.totalFileSize < 0 {
		s.totalFileSize = 0
	}
	delete(s.sessions, key)
}

func (s *baselineSessionStore) evictLRULocked(keepKey string, needed int64) {
	for s.totalFileSize+needed > s.maxTotalBytes {
		var oldestKey string
		var oldest *baselineSession
		for k, sess := range s.sessions {
			if k == keepKey {
				continue
			}
			if oldest == nil || sess.lastRead.Before(oldest.lastRead) {
				oldestKey, oldest = k, sess
			}
		}
		if oldest == nil {
			break
		}
		s.deleteLocked(oldestKey, oldest)
	}
}

func (s *baselineSessionStore) get(key string) *baselineSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepExpiredLocked(now)
	sess, ok := s.sessions[key]
	if !ok {
		return nil
	}
	sess.lastRead = now
	return sess
}

func (s *baselineSessionStore) create(key string, items []dto.ClusterBaselineItem) (*baselineSession, error) {
	if s.dir == "" {
		return nil, errors.New("baseline export directory is not configured")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	rpBytes := make([]byte, 8)
	_, _ = rand.Read(rpBytes)
	readPoint := hex.EncodeToString(rpBytes)
	filePath := filepath.Join(s.dir, fmt.Sprintf("%s-%s.jsonl", key[:min(16, len(key))], readPoint))
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriter(f)
	var written int64
	var totalBytes int64
	for i, item := range items {
		line, err := json.Marshal(item)
		if err != nil {
			_ = f.Close()
			_ = os.Remove(filePath)
			return nil, err
		}
		line = append(line, '\n')
		written += int64(len(line))
		if written > s.maxFileBytes {
			_ = f.Close()
			_ = os.Remove(filePath)
			return nil, &baselineTooLargeError{items: len(items), bytes: written, capBytes: s.maxFileBytes, at: i}
		}
		if _, err := bw.Write(line); err != nil {
			_ = f.Close()
			_ = os.Remove(filePath)
			return nil, err
		}
		if item.Size > 0 {
			totalBytes += item.Size
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(filePath)
		return nil, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(filePath)
		return nil, err
	}
	now := s.now()
	sess := &baselineSession{
		key:        key,
		readPoint:  readPoint,
		filePath:   filePath,
		fileBytes:  written,
		totalBytes: totalBytes,
		itemCount:  len(items),
		lastRead:   now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepExpiredLocked(now)
	if prev, ok := s.sessions[key]; ok {
		s.deleteLocked(key, prev)
	}
	s.evictLRULocked(key, written)
	s.sessions[key] = sess
	s.totalFileSize += written
	return sess, nil
}

func (s *baselineSessionStore) readPage(sess *baselineSession, cursor string) ([]dto.ClusterBaselineItem, string, error) {
	f, err := os.Open(sess.filePath)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	skipping := cursor != ""
	page := make([]dto.ClusterBaselineItem, 0, min(s.pageSize, sess.itemCount))
	nextCursor := ""
	for scanner.Scan() {
		var item dto.ClusterBaselineItem
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			return nil, "", err
		}
		if skipping {
			if item.ConsumerPath == cursor {
				skipping = false
			}
			continue
		}
		if len(page) < s.pageSize {
			page = append(page, item)
		} else {
			nextCursor = page[len(page)-1].ConsumerPath
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, "", err
	}
	return page, nextCursor, nil
}

type baselineTooLargeError struct {
	items    int
	bytes    int64
	capBytes int64
	at       int
}

func (e *baselineTooLargeError) Error() string {
	return fmt.Sprintf("baseline export (%d items, %d bytes) exceeds %d byte cap", e.items, e.bytes, e.capBytes)
}

func handleClusterBaseline(
	w http.ResponseWriter,
	r *http.Request,
	bundle *enrollmentBundle,
	st *store.Store,
	receiver *materialReceiver,
	sessions *baselineSessionStore,
	closure func() *messages.Refusal,
) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeMemberRouteProductError(w, http.StatusBadRequest, api.ErrorClusterRequestInvalid, "query parameters are not allowed", nil)
		return
	}
	if closure != nil {
		if refusal := closure(); refusal != nil {
			messages.WriteRefusal(w, refusal)
			return
		}
	}
	var holders *materialHolders
	if receiver != nil {
		holders = receiver.holders
	}
	if holders != nil {
		if ref := holders.closedFor(""); ref != nil {
			ref.write(w)
			return
		}
	}
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		writeBaselineForbidden(w)
		return
	}
	now := time.Now().UTC()
	leaf := r.TLS.PeerCertificates[0]
	key, err := bundle.trust.VerifyMember(leaf, now)
	if err != nil {
		writeBaselineForbidden(w)
		return
	}
	if holders != nil {
		if ref := holders.closedFor(key); ref != nil {
			ref.write(w)
			return
		}
	}
	reader, err := st.ClusterMaterialReaderForVerifiedKey(r.Context(), bundle.info.ClusterID, key)
	if errors.Is(err, store.ErrClusterAdmissionRejected) {
		writeBaselineForbidden(w)
		return
	}
	if err != nil {
		w.Header().Set(materialRefusalHeader, materialRefusalAuthorization)
		messages.WriteRefusal(w, messages.Retryable(api.ErrorClusterUnavailable, proto.ConnectRetryAfterSeconds*time.Second, nil, "cluster database is unavailable"))
		return
	}
	host, _, err := net.SplitHostPort(reader.Admission.Address)
	if err != nil || leaf.VerifyHostname(host) != nil {
		writeBaselineForbidden(w)
		return
	}
	isMember := false
	if holders != nil {
		holders.mu.Lock()
		isMember = holders.members[key]
		holders.mu.Unlock()
	}
	windowRemainingSec := int64(store.MaxClusterInvitationTTL / time.Second)
	if !isMember {
		end := reader.Admission.AdmittedAt.Add(reader.JoinWindow)
		if now.After(end) {
			writeBaselineForbidden(w)
			return
		}
		windowRemainingSec = max(0, int64(end.Sub(now)/time.Second))
	}

	var req dto.ClusterBaselineRequest
	if r.Body != nil {
		if !decodeOptionalMemberRouteJSON(w, r, &req) {
			return
		}
	}
	if sessions == nil {
		messages.WriteRefusal(w, messages.Retryable(api.ErrorClusterUnavailable, proto.ConnectRetryAfterSeconds*time.Second, nil, "baseline export is unavailable"))
		return
	}
	release, acquired := sessions.acquire(key)
	if !acquired {
		(&materialReadRefusal{status: http.StatusTooManyRequests, reason: "too many in-flight baseline requests"}).write(w)
		return
	}
	defer release()

	var sess *baselineSession
	if req.Cursor != "" {
		sess = sessions.get(key)
		if sess == nil {
			writeMemberRouteProductError(w, http.StatusConflict, messages.ErrorClusterJoinBaselineExpired, "baseline export session expired; request a new baseline", nil)
			return
		}
	} else {
		sess = sessions.get(key)
		if sess == nil {
			items, err := deriveBaselineItems(r.Context(), st, bundle, receiver)
			if err != nil {
				w.Header().Set(materialRefusalHeader, materialRefusalAuthorization)
				messages.WriteRefusal(w, messages.Retryable(api.ErrorClusterUnavailable, proto.ConnectRetryAfterSeconds*time.Second, nil, "failed to derive cluster baseline"))
				return
			}
			sess, err = sessions.create(key, items)
			if err != nil {
				var tooLarge *baselineTooLargeError
				if errors.As(err, &tooLarge) {
					writeMemberRouteProductError(w, http.StatusUnprocessableEntity, messages.ErrorClusterJoinBaselineTooLarge, tooLarge.Error(), map[string]any{
						"items":     tooLarge.items,
						"bytes":     tooLarge.bytes,
						"cap_bytes": tooLarge.capBytes,
					})
					return
				}
				messages.WriteRefusal(w, messages.Retryable(api.ErrorClusterUnavailable, proto.ConnectRetryAfterSeconds*time.Second, nil, "failed to store baseline export"))
				return
			}
		}
	}
	page, nextCursor, err := sessions.readPage(sess, req.Cursor)
	if err != nil {
		writeMemberRouteProductError(w, http.StatusConflict, messages.ErrorClusterJoinBaselineExpired, "baseline export session expired; request a new baseline", nil)
		return
	}
	writeMemberRouteJSON(w, http.StatusOK, dto.ClusterBaselineResponse{
		ReadPoint:              sess.readPoint,
		Items:                  page,
		NextCursor:             nextCursor,
		TotalBytes:             sess.totalBytes,
		WindowRemainingSeconds: windowRemainingSec,
	})
}

func writeBaselineForbidden(w http.ResponseWriter) {
	w.Header().Set(materialManifestRefusalHeader, messages.ErrorMaterialReadForbidden)
	writeMemberRouteProductError(w, http.StatusForbidden, messages.ErrorMaterialReadForbidden, "material read forbidden", nil)
}

func decodeOptionalMemberRouteJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeMemberRouteProductError(w, http.StatusBadRequest, api.ErrorClusterRequestInvalid, "invalid request body", nil)
		return false
	}
	if len(data) == 0 {
		return true
	}
	if data[0] != '{' {
		writeMemberRouteProductError(w, http.StatusBadRequest, api.ErrorClusterRequestInvalid, "invalid request body", nil)
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		writeMemberRouteProductError(w, http.StatusBadRequest, api.ErrorClusterRequestInvalid, "invalid request body", nil)
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeMemberRouteProductError(w, http.StatusBadRequest, api.ErrorClusterRequestInvalid, "invalid request body", nil)
		return false
	}
	return true
}

// deriveBaselineItems derives the join baseline in two phases per ADR 0137
// decision 19:
//  1. One read-only transaction reads trust-root manifest pointers and runs
//     materialWantedAt (no disk or network I/O inside the transaction).
//  2. Outside the transaction, reads each manifest (locally or via holder
//     fetch) and lists non-secret trust-root entries FIRST, followed by
//     data-tier items, excluding master-secret and member-identity.
func deriveBaselineItems(ctx context.Context, st *store.Store, bundle *enrollmentBundle, receiver *materialReceiver) ([]dto.ClusterBaselineItem, error) {
	var pointers []store.MaterialManifestRecord
	var wanted materialWanted
	if err := st.WithMaterialReadTx(ctx, func(tx *store.MaterialReadTx) error {
		var err error
		pointers, err = tx.AdmittedMaterialManifests(ctx, bundle.info.ClusterID)
		if err != nil {
			return err
		}
		wanted, err = materialWantedAt(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}

	expected := store.ClusterIdentity{
		ClusterID:     bundle.info.ClusterID,
		CAFingerprint: bundle.info.CAFingerprint,
		Protocol:      bundle.info.Protocol,
	}
	replicasRoot := ""
	if receiver != nil {
		replicasRoot = receiver.root
	} else if bundle.dataDir != "" {
		replicasRoot = filepath.Join(bundle.dataDir, "material-replicas")
	}

	seenPath := make(map[string]bool)
	trustItems := make([]dto.ClusterBaselineItem, 0, len(pointers)*4)
	for _, ptr := range pointers {
		if !validMaterialDigest(ptr.Digest) || ptr.Bytes <= 0 {
			continue
		}
		manifestConsumerPath := filepath.ToSlash(filepath.Join("material-replicas", ptr.Digest[:2], ptr.Digest))
		if !seenPath[manifestConsumerPath] {
			seenPath[manifestConsumerPath] = true
			trustItems = append(trustItems, dto.ClusterBaselineItem{
				Class:        baselineManifestClass,
				Key:          ptr.Digest,
				ConsumerPath: manifestConsumerPath,
				Size:         ptr.Bytes,
			})
		}
		raw := readOrFetchBaselineManifest(ctx, st, bundle, replicasRoot, ptr)
		if len(raw) == 0 {
			continue
		}
		manifest, err := parseMaterialManifest(raw, expected, uint64(ptr.SourceMemberID), ptr.SourceKey)
		if err != nil {
			continue
		}
		for _, f := range manifest.Files {
			if memberdata.Secret(f.Class) {
				continue
			}
			consumerPath := filepath.ToSlash(f.Path)
			if seenPath[consumerPath] {
				continue
			}
			seenPath[consumerPath] = true
			trustItems = append(trustItems, dto.ClusterBaselineItem{
				Class:        string(f.Class),
				Key:          f.SHA256,
				ConsumerPath: consumerPath,
				Size:         f.Bytes,
			})
		}
	}
	slices.SortFunc(trustItems, func(a, b dto.ClusterBaselineItem) int {
		if a.ConsumerPath < b.ConsumerPath {
			return -1
		}
		if a.ConsumerPath > b.ConsumerPath {
			return 1
		}
		return 0
	})

	dataItems := make([]dto.ClusterBaselineItem, 0, len(wanted.Items))
	for _, item := range wanted.Items {
		if memberdata.Secret(item.Class) {
			continue
		}
		consumerPath := filepath.ToSlash(item.Path)
		if seenPath[consumerPath] {
			continue
		}
		seenPath[consumerPath] = true
		dataItems = append(dataItems, dto.ClusterBaselineItem{
			Class:        string(item.Class),
			Key:          item.Key,
			ConsumerPath: consumerPath,
			Size:         item.Bytes,
		})
	}
	slices.SortFunc(dataItems, func(a, b dto.ClusterBaselineItem) int {
		if a.ConsumerPath < b.ConsumerPath {
			return -1
		}
		if a.ConsumerPath > b.ConsumerPath {
			return 1
		}
		return 0
	})

	// Trust roots FIRST, data tier SECOND (ADR 0137 decision 19).
	return append(trustItems, dataItems...), nil
}

func readOrFetchBaselineManifest(ctx context.Context, st *store.Store, bundle *enrollmentBundle, replicasRoot string, ptr store.MaterialManifestRecord) []byte {
	if replicasRoot != "" {
		localPath := filepath.Join(replicasRoot, ptr.Digest[:2], ptr.Digest)
		if raw, err := readReceivedMaterial(ctx, localPath, ptr.Digest, ptr.Bytes); err == nil {
			return raw
		}
	}
	if bundle == nil || st == nil {
		return nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	holders, err := st.MaterialHoldersWithPrefix(fetchCtx, ptr.Digest)
	if err != nil || len(holders) == 0 {
		return nil
	}
	var out []byte
	_, _, err = streamMaterialFromHolders(fetchCtx, st, bundle, holders, ptr.Bytes, func(_ string, body io.Reader, _ int64) error {
		data, readErr := io.ReadAll(io.LimitReader(body, ptr.Bytes+1))
		if readErr != nil || int64(len(data)) != ptr.Bytes {
			return errors.New("manifest length mismatch")
		}
		out = data
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}
