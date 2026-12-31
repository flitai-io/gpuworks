//go:build linux

package enrollment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
)

// CheckSingleMemberOwner verifies dataDir belongs to the current effective UID
// and holds an existing native single-member database directory.
func CheckSingleMemberOwner(dataDir, dbPath string) error {
	dirInfo, err := os.Stat(dataDir)
	if err != nil {
		return err
	}
	if owner, ok := dirInfo.Sys().(*syscall.Stat_t); !ok || owner.Uid != uint32(os.Geteuid()) {
		return errors.New("run cluster-init as the existing data directory owner")
	}
	if info, err := os.Lstat(dbPath + ".dqlite"); err != nil || !info.IsDir() {
		return errors.New("cluster-init requires an existing native single-member database")
	}
	return nil
}

// ClearPendingMarker removes the .pending file under <dataDir>/<enrollDir> and
// syncs its parent directory.
func ClearPendingMarker(dataDir, enrollDir string) error {
	marker := filepath.Join(dataDir, enrollDir, ".pending")
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("identity committed; repeat cluster-init to finish: %w", err)
	}
	return liveexpand.SyncDir(filepath.Dir(marker))
}

// InitialBundleSpec describes the non-secret metadata written into
// cluster-enrollment/config.json during single-member cluster initialization.
type InitialBundleSpec struct {
	ClusterID     string `json:"cluster_id"`
	CAFingerprint string `json:"ca_fingerprint"`
	Protocol      uint   `json:"protocol"`
	ListenAddress string `json:"listen_address"`
	PublicURL     string `json:"public_url"`
	StorageTier   string `json:"storage_tier,omitempty"`
}

// StageInitialBundle generates a fresh cluster CA, member key/certificate, and
// master-key binding, then atomically stages them under <dataDir>/<enrollDir>
// with a .pending marker so interrupted initializations can resume safely.
func StageInitialBundle(ctx context.Context, dataDir, enrollDir, publicAddress, listen, publicURL, storageTier string, protocol uint, master []byte) error {
	clusterID := auth.NewToken(16)
	if clusterID == "" {
		return errors.New("generate cluster identity")
	}
	now := time.Now().UTC()
	ca, caKey, err := identity.NewAuthority(clusterID, now)
	if err != nil {
		return err
	}
	pin, err := identity.CertificateFingerprint(ca)
	if err != nil {
		return err
	}
	issuer, err := identity.LoadAuthority(ca, caKey, clusterID, pin, now)
	if err != nil {
		return err
	}
	key, err := identity.NewMemberKey()
	if err != nil {
		return err
	}
	csr, err := identity.NewMemberCSR(key)
	if err != nil {
		return err
	}
	fingerprint, err := identity.CSRKeyFingerprint(csr)
	if err != nil {
		return err
	}
	certificate, err := issuer.IssueMember(csr, fingerprint, publicAddress, now, identity.MemberLifetime)
	if err != nil {
		return err
	}
	config, err := json.MarshalIndent(InitialBundleSpec{
		ClusterID:     clusterID,
		CAFingerprint: pin,
		Protocol:      protocol,
		ListenAddress: listen,
		PublicURL:     publicURL,
		StorageTier:   storageTier,
	}, "", "  ")
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, caKey)
	_, _ = mac.Write(master)
	binding := []byte(hex.EncodeToString(mac.Sum(nil)))
	files := map[string][]byte{
		"config.json":    config,
		"ca.pem":         ca,
		"ca.key":         caKey,
		"server.pem":     certificate,
		"server.key":     key,
		"master.binding": binding,
		".pending":       []byte("repeat the same offline cluster-init to complete initialization\n"),
	}
	return liveexpand.StageDirectoryAtomically(ctx, dataDir, ".cluster-enrollment-", filepath.Join(dataDir, enrollDir), files)
}

// CheckPendingBundle verifies the relationship between on-disk enrollment
// materials and an existing database cluster identity before staging.
func CheckPendingBundle(dataDir, enrollDir string, hasBundle, hasCurrent bool) error {
	if hasBundle && !hasCurrent {
		if _, err := os.Lstat(filepath.Join(dataDir, enrollDir, ".pending")); err != nil {
			return errors.New("completed enrollment materials have no matching database identity; restore a coherent snapshot")
		}
	}
	if !hasBundle && hasCurrent {
		return errors.New("cluster identity exists but its enrollment materials are missing; restore them instead of regenerating")
	}
	return nil
}

// VerifyInitialBundleMatch verifies staged enrollment config and database
// identity match the requested listen/public/tier parameters.
func VerifyInitialBundleMatch(bundle InitialBundleSpec, listen, publicURL, storageTier string, hasCurrent bool, curID, curPin string, curProto uint) error {
	if bundle.ListenAddress != listen || bundle.PublicURL != publicURL || bundle.StorageTier != storageTier {
		return errors.New("existing enrollment configuration differs; initialization never replaces it")
	}
	if hasCurrent && (curID != bundle.ClusterID || curPin != bundle.CAFingerprint || curProto != bundle.Protocol) {
		return errors.New("enrollment materials differ from the existing database identity")
	}
	return nil
}
