//go:build linux && dqlite

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/enrollment"
	"gpuworks.ai/gpuworks/internal/server/memberdata"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const (
	joinBaselineMinWindowBeforeRaft = 60 * time.Second
	joinBaselineStallTimeout        = 5 * time.Minute
	joinBaselineProgressInterval    = 10 * time.Second
)

// BaselineClassRemaining is the typed per-class count carried in
// CLUSTER_JOIN_BASELINE_STALLED params (ADR 0137 decision 19).
type BaselineClassRemaining struct {
	Class string `json:"class"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

// BaselineNoVerdictHolder describes one holder's refusal on a stalled item.
type BaselineNoVerdictHolder struct {
	MemberID string         `json:"member_id"`
	Code     string         `json:"code"`
	Params   map[string]any `json:"params,omitempty"`
}

// BaselineNoVerdictItem describes one baseline item whose fetch produced
// *memberdata.NoVerdictError.
type BaselineNoVerdictItem struct {
	Class   string                    `json:"class"`
	Key     string                    `json:"key"`
	Holders []BaselineNoVerdictHolder `json:"holders"`
}

// importClusterJoinBaseline fetches the paginated baseline from an answering
// cluster member, checks free space, imports trust-root entries first and
// data-tier entries second, and enforces the 60-second minimum remaining read
// window before StartAuthorizedDatabase (ADR 0137 decision 19).
func importClusterJoinBaseline(ctx context.Context, dataDir string, hold *clusterJoinHold, localID uint64, log *slog.Logger) error {
	if hold == nil || dataDir == "" {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	root, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return err
	}
	snapshot, err := hold.liveSnapshot(ctx)
	if err != nil {
		return err
	}
	// Collect all unrevoked holders at read point (ADR 0137 decision 19 precondition).
	members := make([]store.ClusterTransportMember, 0, len(snapshot.Members))
	for _, m := range snapshot.Members {
		members = append(members, store.ClusterTransportMember{
			ID:               m.ID,
			Address:          m.Address,
			Role:             m.Role,
			KeyFingerprint:   m.KeyFingerprint,
			EnrollmentOrigin: m.EnrollmentOrigin,
		})
	}
	bundle, err := joinBaselineEnrollmentBundle(root, hold)
	if err != nil {
		return err
	}
	items, totalBytes, windowDeadline, err := fetchAllBaselinePages(ctx, hold, members)
	if err != nil {
		return err
	}
	// Pre-check available disk space against total baseline bytes.
	if totalBytes > 0 {
		var stfs unix.Statfs_t
		if err := unix.Statfs(root, &stfs); err == nil {
			freeBytes := int64(stfs.Bavail) * int64(stfs.Bsize)
			if freeBytes < totalBytes {
				return messages.NewProductError(
					messages.ErrorClusterJoinBaselineNoSpace,
					fmt.Sprintf("not enough free disk space for baseline import: need %d bytes, %d bytes available", totalBytes, freeBytes),
					map[string]any{"need_bytes": totalBytes, "free_bytes": freeBytes},
				)
			}
		}
	}

	replicasRoot := filepath.Join(root, "material-replicas")
	if err := os.MkdirAll(replicasRoot, 0o700); err != nil {
		return err
	}
	receiver, err := newMaterialReceiver(replicasRoot, localID)
	if err != nil {
		return err
	}

	pending := items
	fetchedCount := 0
	var fetchedBytes int64
	lastProgress := time.Now()
	lastLog := time.Now()
	stallBudget := joinBaselineStallTimeout

	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var nextPending []dto.ClusterBaselineItem
		var noVerdicts []BaselineNoVerdictItem
		progressed := false

		for _, item := range pending {
			if err := ctx.Err(); err != nil {
				return err
			}
			if alreadyPresentBaselineItem(root, replicasRoot, item) {
				fetchedCount++
				fetchedBytes += item.Size
				progressed = true
				lastProgress = time.Now()
				continue
			}
			fetchErr := fetchOneBaselineItem(ctx, root, bundle, receiver, localID, members, item)
			if fetchErr == nil {
				fetchedCount++
				fetchedBytes += item.Size
				progressed = true
				lastProgress = time.Now()
			} else if errors.Is(fetchErr, syscall.ENOSPC) {
				freeBytes := availableDirBytes(root)
				return messages.WrapProductError(
					messages.ErrorClusterJoinBaselineNoSpace,
					fmt.Sprintf("disk full during baseline import: need %d bytes, %d bytes available", item.Size, freeBytes),
					map[string]any{"need_bytes": item.Size, "free_bytes": freeBytes},
					fetchErr,
				)
			} else {
				var forbidden *memberdata.ReadForbiddenError
				if errors.As(fetchErr, &forbidden) {
					remCount, remBytes := remainingBaselineStats(nextPending, pending)
					if !windowDeadline.IsZero() && time.Now().After(windowDeadline) {
						return messages.WrapProductError(
							messages.ErrorClusterJoinAdmissionExpired,
							"join admission read window expired during baseline import",
							map[string]any{
								"fetched":         fetchedCount,
								"remaining":       remCount,
								"remaining_bytes": remBytes,
							},
							fetchErr,
						)
					}
					return messages.WrapProductError(messages.ErrorMaterialReadForbidden, "material read forbidden during baseline import", nil, fetchErr)
				}
				var notHeld *memberdata.NotHeldError
				if errors.As(fetchErr, &notHeld) || errors.Is(fetchErr, errMaterialNotHeld) {
					// Data-tier items not held by any reachable unrevoked member
					// are cluster-wide degradation gaps and do not block join;
					// trust-root items cannot be skipped (ADR 0137 decision 19).
					if !isBaselineTrustRoot(item.Class) {
						fetchedCount++
						progressed = true
						lastProgress = time.Now()
						continue
					}
				}
				// NoVerdictError or trust-root retry: keep in pending.
				nextPending = append(nextPending, item)
				var nv *memberdata.NoVerdictError
				if errors.As(fetchErr, &nv) {
					noVerdicts = append(noVerdicts, BaselineNoVerdictItem{
						Class: item.Class,
						Key:   item.Key,
					})
				}
			}

			if time.Since(lastLog) >= joinBaselineProgressInterval {
				lastLog = time.Now()
				remBytes := max(int64(0), totalBytes-fetchedBytes)
				remWin := int64(0)
				if !windowDeadline.IsZero() {
					remWin = max(int64(0), int64(time.Until(windowDeadline)/time.Second))
				}
				log.InfoContext(ctx, "cluster join baseline import progress",
					"fetched", fetchedCount, "fetched_bytes", fetchedBytes,
					"remaining", len(pending)-fetchedCount, "remaining_bytes", remBytes,
					"window_remaining_seconds", remWin)
			}
		}

		pending = nextPending
		if len(pending) == 0 {
			break
		}
		if !progressed && time.Since(lastProgress) >= stallBudget {
			return baselineStalledError(fetchedCount, pending, noVerdicts)
		}
		if !windowDeadline.IsZero() && time.Now().After(windowDeadline) {
			remBytes := sumBaselineBytes(pending)
			return messages.NewProductError(
				messages.ErrorClusterJoinAdmissionExpired,
				"join admission read window expired during baseline import",
				map[string]any{
					"fetched":         fetchedCount,
					"remaining":       len(pending),
					"remaining_bytes": remBytes,
				},
			)
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}

	// Enforce minimum 60-second remaining read window before starting Raft
	// (ADR 0137 decision 19).
	if !windowDeadline.IsZero() && time.Until(windowDeadline) < joinBaselineMinWindowBeforeRaft {
		return messages.NewProductError(
			messages.ErrorClusterJoinAdmissionExpired,
			"less than 60 seconds remain in the join admission read window before starting the database member",
			map[string]any{
				"window_seconds":  max(int64(0), int64(time.Until(windowDeadline)/time.Second)),
				"fetched":         fetchedCount,
				"remaining":       0,
				"remaining_bytes": int64(0),
			},
		)
	}
	return nil
}

func fetchAllBaselinePages(ctx context.Context, hold *clusterJoinHold, members []store.ClusterTransportMember) ([]dto.ClusterBaselineItem, int64, time.Time, error) {
	endpoints := []string{hold.info.EnrollmentURL}
	for _, m := range members {
		if m.EnrollmentOrigin == "" {
			continue
		}
		u := strings.TrimSuffix(m.EnrollmentOrigin, "/") + "/api/v1/cluster/enrollment/certificate"
		if u != hold.info.EnrollmentURL {
			endpoints = append(endpoints, u)
		}
	}
	var lastErr error
	for _, ep := range endpoints {
		client, err := enrollment.NewClient(ep, hold.info.ClusterID, hold.info.CAFingerprint, hold.info.Protocol)
		if err != nil {
			lastErr = err
			continue
		}
		items, totalBytes, windowDeadline, err := fetchBaselineFromEndpoint(ctx, client, []byte(hold.snapshot.CertificatePEM), hold.key)
		client.Close()
		if err == nil {
			return items, totalBytes, windowDeadline, nil
		}
		var statusErr *enrollment.StatusError
		if errors.As(err, &statusErr) {
			if statusErr.ProductCode == messages.ErrorClusterJoinBaselineTooLarge {
				return nil, 0, time.Time{}, messages.NewProductError(statusErr.ProductCode, statusErr.Error(), statusErr.Params)
			}
			if statusErr.ProductCode == messages.ErrorMaterialReadForbidden {
				return nil, 0, time.Time{}, messages.NewProductError(messages.ErrorClusterJoinAdmissionExpired, statusErr.Error(), statusErr.Params)
			}
		}
		lastErr = err
	}
	return nil, 0, time.Time{}, lastErr
}

func fetchBaselineFromEndpoint(ctx context.Context, client *enrollment.Client, certPEM, keyPEM []byte) ([]dto.ClusterBaselineItem, int64, time.Time, error) {
	var all []dto.ClusterBaselineItem
	var totalBytes int64
	var windowDeadline time.Time
	cursor := ""
	for attempt := 0; attempt < 1000; attempt++ {
		resp, err := client.FetchBaselinePage(ctx, certPEM, keyPEM, cursor)
		if err != nil {
			var statusErr *enrollment.StatusError
			if errors.As(err, &statusErr) && statusErr.ProductCode == messages.ErrorClusterJoinBaselineExpired && cursor != "" {
				// Session expired/evicted mid-pagination: restart from page 1.
				all = all[:0]
				cursor = ""
				continue
			}
			return nil, 0, time.Time{}, err
		}
		if cursor == "" {
			totalBytes = resp.TotalBytes
			if resp.WindowRemainingSeconds > 0 {
				windowDeadline = time.Now().Add(time.Duration(resp.WindowRemainingSeconds) * time.Second)
			}
		}
		all = append(all, resp.Items...)
		if resp.NextCursor == "" {
			return all, totalBytes, windowDeadline, nil
		}
		cursor = resp.NextCursor
	}
	return nil, 0, time.Time{}, errors.New("baseline pagination exceeded maximum page limit")
}

func joinBaselineEnrollmentBundle(root string, hold *clusterJoinHold) (*enrollmentBundle, error) {
	trust, err := identity.NewTrust([]byte(hold.snapshot.Secrets.CACertificatePEM), hold.info.ClusterID, hold.info.CAFingerprint, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	member, err := identity.NewMemberCertificate(trust, []byte(hold.snapshot.CertificatePEM), hold.key, time.Now().UTC(), identity.MemberCertificateOptions{})
	if err != nil {
		return nil, err
	}
	return &enrollmentBundle{
		dataDir: root,
		info: EnrollmentInfo{
			ClusterID:     hold.info.ClusterID,
			CAFingerprint: hold.info.CAFingerprint,
			Protocol:      hold.info.Protocol,
			PublicURL:     hold.info.EnrollmentOrigin,
		},
		trust:  trust,
		member: member,
	}, nil
}

func alreadyPresentBaselineItem(root, replicasRoot string, item dto.ClusterBaselineItem) bool {
	if item.Class == string(memberdata.ClassCatalogPackage) || item.Class == string(memberdata.ClassRuntimeAsset) {
		target := filepath.Join(root, filepath.FromSlash(item.ConsumerPath))
		info, err := os.Stat(target)
		return err == nil && info.IsDir()
	}
	if !validMaterialDigest(item.Key) {
		return false
	}
	target := filepath.Join(root, filepath.FromSlash(item.ConsumerPath))
	if fileMatchesDigest(target, item.Key, item.Size) {
		return true
	}
	if item.Class == baselineManifestClass {
		replica := filepath.Join(replicasRoot, item.Key[:2], item.Key)
		return fileMatchesDigest(replica, item.Key, item.Size)
	}
	return false
}

func fileMatchesDigest(path, wantDigest string, wantSize int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return false
	}
	if wantSize > 0 && n != wantSize {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == wantDigest
}

func fetchOneBaselineItem(ctx context.Context, root string, bundle *enrollmentBundle, receiver *materialReceiver, localID uint64, members []store.ClusterTransportMember, item dto.ClusterBaselineItem) error {
	if item.Class == string(memberdata.ClassCatalogPackage) || item.Class == string(memberdata.ClassRuntimeAsset) {
		return fetchMaterialPackageFrom(ctx, root, bundle, localID, members, item.Key)
	}
	if !validMaterialDigest(item.Key) {
		return nil
	}
	limit := item.Size
	if limit <= 0 {
		limit = maxMaterialReplicaBytes
	}
	err := askMembersInTurn(ctx, localID, members, func(reqCtx context.Context, member store.ClusterTransportMember) (materialHolderAnswer, error) {
		return askMaterialHolder(reqCtx, bundle, member, materialReplicaPath, item.Key, limit, func(body io.Reader, _ int64) error {
			if _, recvErr := receiver.receive(reqCtx, item.Key, body); recvErr != nil {
				return recvErr
			}
			if item.Class == baselineManifestClass {
				return nil
			}
			return installBaselineConsumerFile(root, filepath.Join(receiver.root, item.Key[:2], item.Key), item.ConsumerPath)
		})
	})
	return err
}

func installBaselineConsumerFile(root, replicaPath, consumerRel string) error {
	clean := filepath.Clean(filepath.FromSlash(consumerRel))
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return errors.New("invalid baseline consumer path")
	}
	dest := filepath.Join(root, clean)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	src, err := os.Open(replicaPath)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".baseline-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, dest)
}

func isBaselineTrustRoot(class string) bool {
	return class == baselineManifestClass || class == string(memberdata.ClassSSHHostKeys) || class == string(memberdata.ClassAgentOverride)
}

func availableDirBytes(dir string) int64 {
	var stfs unix.Statfs_t
	if err := unix.Statfs(dir, &stfs); err != nil {
		return 0
	}
	return int64(stfs.Bavail) * int64(stfs.Bsize)
}

func sumBaselineBytes(items []dto.ClusterBaselineItem) int64 {
	var total int64
	for _, item := range items {
		if item.Size > 0 {
			total += item.Size
		}
	}
	return total
}

func remainingBaselineStats(nextPending, current []dto.ClusterBaselineItem) (int, int64) {
	if len(nextPending) > 0 {
		return len(nextPending), sumBaselineBytes(nextPending)
	}
	return len(current), sumBaselineBytes(current)
}

func baselineStalledError(fetched int, remaining []dto.ClusterBaselineItem, noVerdicts []BaselineNoVerdictItem) error {
	byClass := map[string]*BaselineClassRemaining{}
	for _, item := range remaining {
		entry := byClass[item.Class]
		if entry == nil {
			entry = &BaselineClassRemaining{Class: item.Class}
			byClass[item.Class] = entry
		}
		entry.Count++
		if item.Size > 0 {
			entry.Bytes += item.Size
		}
	}
	classes := make([]BaselineClassRemaining, 0, len(byClass))
	for _, entry := range byClass {
		classes = append(classes, *entry)
	}
	return messages.NewProductError(
		messages.ErrorClusterJoinBaselineStalled,
		fmt.Sprintf("baseline import stalled with %d items remaining", len(remaining)),
		map[string]any{
			"fetched":         fetched,
			"remaining":       len(remaining),
			"remaining_bytes": sumBaselineBytes(remaining),
			"classes":         classes,
			"no_verdict":      noVerdicts,
		},
	)
}

// advanceJoinReplacement calls POST /_cluster/replacement on the database
// leader, following CLUSTER_NOT_LEADER and retrying CLUSTER_REPLACEMENT_IN_PROGRESS.
func advanceJoinReplacement(ctx context.Context, info ClusterJoinInfo, certPEM, keyPEM []byte, ownID uint64) (dto.ClusterReplacementResponse, error) {
	var out dto.ClusterReplacementResponse
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		var known []enrollment.ClusterMember
		if c, err := enrollment.NewClient(info.EnrollmentURL, info.ClusterID, info.CAFingerprint, info.Protocol); err == nil {
			if snap, snapErr := c.FetchClusterMembership(ctx, certPEM, keyPEM); snapErr == nil {
				known = snap.Members
			}
			c.Close()
		}
		err := callMemberRouteOnLeader(ctx, info.EnrollmentURL, info.ClusterID, info.CAFingerprint, info.Protocol, certPEM, keyPEM, known, func(c *enrollment.Client) error {
			resp, callErr := c.RequestClusterReplacement(ctx, certPEM, keyPEM, ownID)
			if callErr == nil {
				out = resp
			}
			return callErr
		})
		if err == nil {
			return out, nil
		}
		var statusErr *enrollment.StatusError
		if errors.As(err, &statusErr) {
			if statusErr.ProductCode == messages.ErrorClusterReplacementInProgress || statusErr.Unavailable() {
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return out, ctx.Err()
				case <-timer.C:
				}
				continue
			}
			if statusErr.ProductCode == messages.ErrorMaterialReadForbidden {
				return out, messages.NewProductError(messages.ErrorClusterJoinAdmissionExpired, "join admission read window expired before replacement step 1", statusErr.Params)
			}
			if statusErr.ProductCode != "" {
				return out, messages.NewProductError(statusErr.ProductCode, statusErr.Error(), statusErr.Params)
			}
		}
		return out, err
	}
}
