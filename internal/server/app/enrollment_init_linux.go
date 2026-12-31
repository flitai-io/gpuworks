//go:build linux && dqlite

package app

import (
	"context"
	"errors"
	"path/filepath"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
	"gpuworks.ai/gpuworks/internal/server/enrollment"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func enrollmentPlatform() error { return nil }

// InitializeEnrollment runs against a stopped existing single-member runtime.
func InitializeEnrollment(ctx context.Context, cfg Config, listen, publicURL string) (EnrollmentInfo, error) {
	return InitializeEnrollmentWithTier(ctx, cfg, listen, publicURL, storagetier.Standard)
}

// InitializeEnrollmentWithTier is InitializeEnrollment for a given storage tier.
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
		if err = enrollment.CheckSingleMemberOwner(cfg.DataDir, cfg.DBPath); err != nil {
			return "", nil, err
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
	if bundle, err = readEnrollmentBundle(cfg.DataDir, true); err != nil {
		return result, nil, err
	}
	if err = enrollment.CheckPendingBundle(cfg.DataDir, enrollmentDirectory, bundle != nil, currentErr == nil); err != nil {
		return result, nil, err
	}
	if bundle == nil {
		if err = enrollment.StageInitialBundle(ctx, cfg.DataDir, enrollmentDirectory, publicAddress, listen, publicURL, tier.Recorded(), store.ClusterProtocolVersion, master); err != nil {
			return result, nil, err
		}
		if bundle, err = readEnrollmentBundle(cfg.DataDir, true); err != nil {
			return result, nil, err
		}
	}
	spec := enrollment.InitialBundleSpec{ClusterID: bundle.info.ClusterID, CAFingerprint: bundle.info.CAFingerprint, Protocol: bundle.info.Protocol, ListenAddress: bundle.info.ListenAddress, PublicURL: bundle.info.PublicURL, StorageTier: bundle.info.StorageTier}
	if err = enrollment.VerifyInitialBundleMatch(spec, listen, publicURL, tier.Recorded(), currentErr == nil, current.ClusterID, current.CAFingerprint, current.Protocol); err != nil {
		return result, nil, err
	}
	if _, err = st.InitializeClusterIdentity(ctx, store.ClusterIdentity{ClusterID: bundle.info.ClusterID, CAFingerprint: bundle.info.CAFingerprint, Protocol: bundle.info.Protocol}); err != nil {
		return result, nil, err
	}
	if err = ctx.Err(); err != nil {
		return result, nil, err
	}
	if err = enrollment.ClearPendingMarker(cfg.DataDir, enrollmentDirectory); err != nil {
		return result, nil, err
	}
	return bundle.info, bundle, nil
}

func writeEnrollmentFile(path string, data []byte) error {
	return liveexpand.WritePrivateFile(path, data)
}
func syncEnrollmentDirectory(path string) error { return liveexpand.SyncDir(path) }
