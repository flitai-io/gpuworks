package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type singleNodeInfo struct {
	ID      uint64 `yaml:"ID"`
	Address string `yaml:"Address"`
	Role    int    `yaml:"Role"`
}

// OpenSingleDatabase preserves the embedded node's private address on restart,
// except that a loopback single-member database whose saved port lies inside
// the host's ephemeral port range is moved to a port outside that range before
// starting the database process so outbound connections cannot claim it first.
// It deliberately refuses a multi-member directory: cluster startup needs its
// own identity, transport and admission configuration, not a single-node
// fallback that silently bootstraps a replacement database.
func OpenSingleDatabase(ctx context.Context, dir, name string) (*Database, error) {
	return OpenSingleDatabaseAs(ctx, dir, name, nil)
}

// OpenSingleDatabaseAs is OpenSingleDatabase with the database process run as
// as (DatabaseConfig.RunAs); nil is OpenSingleDatabase.
func OpenSingleDatabaseAs(ctx context.Context, dir, name string, as *HelperAccount) (*Database, error) {
	var info singleNodeInfo
	raw, err := os.ReadFile(filepath.Join(dir, "info.yaml"))
	switch {
	case err == nil:
		if err := yaml.Unmarshal(raw, &info); err != nil {
			return nil, fmt.Errorf("read database identity: %w", err)
		}
		membersRaw, err := os.ReadFile(filepath.Join(dir, "cluster.yaml"))
		if err != nil {
			return nil, fmt.Errorf("read database membership: %w", err)
		}
		var members []singleNodeInfo
		if err := yaml.Unmarshal(membersRaw, &members); err != nil {
			return nil, err
		}
		if info.ID == 0 || len(members) != 1 || (members[0].ID != 0 && members[0].ID != info.ID) || members[0].Address != info.Address {
			return nil, errors.New("database directory is not an established single-member cluster; use explicit cluster startup or recovery")
		}
		if info.Role == 0 && isEphemeralLoopbackAddress(info.Address) {
			canMigrate, err := canMigrateSingleDatabasePort(dir)
			if err != nil {
				return nil, err
			}
			if canMigrate {
				address, release, err := migrateSingleDatabaseAddress(ctx, dir, info.ID, info.Address, as)
				if err != nil {
					return nil, err
				}
				defer release()
				info.Address = address
			}
		}
	case errors.Is(err, os.ErrNotExist):
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if len(entries) != 0 {
			return nil, errors.New("database identity is missing from a nonempty directory; explicit recovery is required")
		}
		// The database process binds the address after it starts; it is
		// held for it until then (database_port.go).
		address, release, err := reserveDatabaseAddress()
		if err != nil {
			return nil, err
		}
		defer release()
		info.Address = address
	default:
		return nil, err
	}
	db, err := OpenDatabase(ctx, DatabaseConfig{Dir: dir, Address: info.Address, Name: name, RunAs: as})
	if err != nil {
		return nil, err
	}
	// cluster.yaml is only a discovery cache, and can initially contain a
	// zero ID. Validate live membership before admitting any application work.
	members, err := db.Members(ctx)
	if err != nil || len(members) != 1 || members[0].ID != db.ID {
		_ = db.Close()
		if err != nil {
			return nil, fmt.Errorf("verify single-member database: %w", err)
		}
		return nil, errors.New("database has multiple members; use explicit cluster startup")
	}
	return db, nil
}

// canMigrateSingleDatabasePort checks that dir is an initialized plain
// single-member directory (regular identity files, existing Raft metadata, and
// no cluster transport or join markers) before rewriting its loopback port.
func canMigrateSingleDatabasePort(dir string) (bool, error) {
	for _, name := range []string{"info.yaml", "cluster.yaml"} {
		stat, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return false, err
		}
		if !stat.Mode().IsRegular() {
			return false, nil
		}
	}
	for _, marker := range []string{".transport-required", ".transport", "join"} {
		_, err := os.Lstat(filepath.Join(dir, marker))
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	hasMetadata := false
	for _, meta := range []string{"metadata1", "metadata2"} {
		stat, err := os.Lstat(filepath.Join(dir, meta))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if stat.Mode().IsRegular() && stat.Size() > 0 {
			hasMetadata = true
		}
	}
	return hasMetadata, nil
}
