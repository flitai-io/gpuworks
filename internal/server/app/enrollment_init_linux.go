//go:build linux && dqlite

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func enrollmentPlatform() error { return nil }

// InitializeEnrollment runs only against a stopped existing single-member
// runtime. Candidate material is durable before the database identity commit;
// interrupted retries reuse it and never replace a different cluster identity.
func InitializeEnrollment(ctx context.Context, cfg Config, listen, publicURL string) (EnrollmentInfo, error) {
	return InitializeEnrollmentWithTier(ctx, cfg, listen, publicURL, storagetier.Standard)
}

// InitializeEnrollmentWithTier is InitializeEnrollment for a cluster whose
// members run the given storage tier. The tier is recorded once with the
// enrollment configuration; repeating the initialization with another tier is
// refused like any other difference.
func InitializeEnrollmentWithTier(ctx context.Context, cfg Config, listen, publicURL string, tier storagetier.Tier) (result EnrollmentInfo, resultErr error) {
	if _, _, err := precheckEnrollmentInit(ctx, &cfg, listen, publicURL, tier, true); err != nil {
		return result, err
	}
	st, err := store.OpenExistingRuntimeWith(ctx, cfg.DBPath, bus.New(), store.OpenOptions{Backend: store.ReplicatedBackend(), Audit: AuditEnabled(cfg.Extensions)})
	if err != nil {
		return result, err
	}
	defer func() { resultErr = errors.Join(resultErr, st.Close()) }()
	info, _, err := initializeEnrollmentOnStore(ctx, cfg, st, listen, publicURL, tier)
	return info, err
}

func precheckEnrollmentInit(ctx context.Context, cfg *Config, listen, publicURL string, tier storagetier.Tier, checkOwner bool) (publicAddress string, master []byte, err error) {
	if err = ctx.Err(); err != nil {
		return "", nil, err
	}
	if _, err = storagetier.Parse(string(tier)); err != nil {
		return "", nil, err
	}
	if publicAddress, err = validateEnrollmentAddresses(listen, publicURL); err != nil {
		return "", nil, err
	}
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(cfg.DataDir, "gpuworks.db")
	}
	if err = store.CheckRestoreCompleted(cfg.DataDir); err != nil {
		return "", nil, err
	}
	if checkOwner {
		dirInfo, statErr := os.Stat(cfg.DataDir)
		if statErr != nil {
			return "", nil, statErr
		}
		if owner, ok := dirInfo.Sys().(*syscall.Stat_t); !ok || owner.Uid != uint32(os.Geteuid()) {
			return "", nil, errors.New("run cluster-init as the existing data directory owner")
		}
		if info, statErr := os.Lstat(cfg.DBPath + ".dqlite"); statErr != nil || !info.IsDir() {
			return "", nil, errors.New("cluster-init requires an existing native single-member database")
		}
	}
	if err = refuseInstalledPlugins(cfg.DataDir); err != nil {
		return "", nil, err
	}
	master, err = enrollmentMasterSecret(cfg.DataDir)
	return publicAddress, master, err
}

func initializeEnrollmentOnStore(ctx context.Context, cfg Config, st *store.Store, listen, publicURL string, tier storagetier.Tier) (result EnrollmentInfo, bundle *enrollmentBundle, err error) {
	publicAddress, master, err := precheckEnrollmentInit(ctx, &cfg, listen, publicURL, tier, false)
	if err != nil {
		return result, nil, err
	}
	current, currentErr := st.ClusterIdentity(ctx)
	if currentErr != nil && !errors.Is(currentErr, store.ErrClusterNotInitialized) {
		return result, nil, currentErr
	}
	bundle, err = readEnrollmentBundle(cfg.DataDir, true)
	if err != nil {
		return result, nil, err
	}
	if bundle != nil && errors.Is(currentErr, store.ErrClusterNotInitialized) {
		if _, err := os.Lstat(filepath.Join(cfg.DataDir, enrollmentDirectory, ".pending")); err != nil {
			return result, nil, errors.New("completed enrollment materials have no matching database identity; restore a coherent snapshot")
		}
	}
	if bundle == nil {
		if currentErr == nil {
			return result, nil, errors.New("cluster identity exists but its enrollment materials are missing; restore them instead of regenerating")
		}
		clusterID := auth.NewToken(16)
		if clusterID == "" {
			return result, nil, errors.New("generate cluster identity")
		}
		now := time.Now().UTC()
		ca, caKey, err := identity.NewAuthority(clusterID, now)
		if err != nil {
			return result, nil, err
		}
		pin, err := identity.CertificateFingerprint(ca)
		if err != nil {
			return result, nil, err
		}
		issuer, err := identity.LoadAuthority(ca, caKey, clusterID, pin, now)
		if err != nil {
			return result, nil, err
		}
		key, err := identity.NewMemberKey()
		if err != nil {
			return result, nil, err
		}
		csr, err := identity.NewMemberCSR(key)
		if err != nil {
			return result, nil, err
		}
		fingerprint, err := identity.CSRKeyFingerprint(csr)
		if err != nil {
			return result, nil, err
		}
		certificate, err := issuer.IssueMember(csr, fingerprint, publicAddress, now, identity.MemberLifetime)
		if err != nil {
			return result, nil, err
		}
		settings := EnrollmentInfo{ClusterID: clusterID, CAFingerprint: pin, Protocol: store.ClusterProtocolVersion, ListenAddress: listen, PublicURL: publicURL, StorageTier: tier.Recorded()}
		config, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return result, nil, err
		}
		files := map[string][]byte{"config.json": config, "ca.pem": ca, "ca.key": caKey, "server.pem": certificate, "server.key": key, "master.binding": enrollmentMasterBinding(caKey, master), ".pending": []byte("repeat the same offline cluster-init to complete initialization\n")}
		if err := liveexpand.StageDirectoryAtomically(ctx, cfg.DataDir, ".cluster-enrollment-", filepath.Join(cfg.DataDir, enrollmentDirectory), files); err != nil {
			return result, nil, err
		}
		bundle, err = readEnrollmentBundle(cfg.DataDir, true)
		if err != nil {
			return result, nil, err
		}
	}
	if bundle.info.ListenAddress != listen || bundle.info.PublicURL != publicURL || bundle.info.StorageTier != tier.Recorded() {
		return result, nil, errors.New("existing enrollment configuration differs; initialization never replaces it")
	}
	if currentErr == nil && (current.ClusterID != bundle.info.ClusterID || current.CAFingerprint != bundle.info.CAFingerprint || current.Protocol != bundle.info.Protocol) {
		return result, nil, errors.New("enrollment materials differ from the existing database identity")
	}
	if _, err := st.InitializeClusterIdentity(ctx, store.ClusterIdentity{ClusterID: bundle.info.ClusterID, CAFingerprint: bundle.info.CAFingerprint, Protocol: bundle.info.Protocol}); err != nil {
		return result, nil, err
	}
	if err := ctx.Err(); err != nil {
		return result, nil, err
	}
	marker := filepath.Join(cfg.DataDir, enrollmentDirectory, ".pending")
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, nil, fmt.Errorf("identity committed; repeat cluster-init to finish: %w", err)
	}
	if err := liveexpand.SyncDir(filepath.Dir(marker)); err != nil {
		return result, nil, err
	}
	return bundle.info, bundle, nil
}

func writeEnrollmentFile(path string, data []byte) error { return liveexpand.WritePrivateFile(path, data) }
func syncEnrollmentDirectory(path string) error           { return liveexpand.SyncDir(path) }
