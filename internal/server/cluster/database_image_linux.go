//go:build linux && dqlite

package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ReadSingleDatabaseImage takes a live, consistent SQLite image from a running
// loopback single-member dqlite database directory without stopping the server
// or blocking writers (uses dqlite's page-snapshot Dump RPC).
func ReadSingleDatabaseImage(ctx context.Context, dir, name string) ([]byte, error) {
	if dir == "" || name == "" {
		return nil, errors.New("single-member image read requires a database directory and name")
	}
	infoPath := filepath.Join(dir, "info.yaml")
	stat, err := os.Lstat(infoPath)
	if err != nil {
		return nil, fmt.Errorf("read single-member identity: %w", err)
	}
	if !stat.Mode().IsRegular() || stat.Size() == 0 || stat.Size() > 1<<20 {
		return nil, errors.New("single-member identity file must be a bounded regular file")
	}
	raw, err := os.ReadFile(infoPath)
	if err != nil {
		return nil, fmt.Errorf("read single-member identity: %w", err)
	}
	var info singleNodeInfo
	if err := yaml.Unmarshal(raw, &info); err != nil {
		return nil, fmt.Errorf("parse single-member identity: %w", err)
	}
	if !isLoopbackAddress(info.Address) {
		return nil, fmt.Errorf("single-member online image requires a loopback address, got %q", info.Address)
	}
	dial := func(dialCtx context.Context, target string) (net.Conn, error) {
		return dialMember(dialCtx, nil, target)
	}
	tmpDir, err := os.MkdirTemp("", "gpuworks-single-image-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	tmpPath := filepath.Join(tmpDir, "image.db")
	if err := ReadDatabaseImage(ctx, info.Address, name, dial, tmpPath); err != nil {
		return nil, err
	}
	return os.ReadFile(tmpPath)
}
