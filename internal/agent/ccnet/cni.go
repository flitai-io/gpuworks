package ccnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// EnsureCNINetwork is EnsureNetwork for nerdctl, which takes neither a bridge
// name nor an inter-container switch when it creates a network. It lets
// nerdctl create the network and then sets both in the
// CNI configuration nerdctl wrote in confDir, which it reads at every
// container start. The firewall rules name the interface, and port isolation
// keeps containers apart at layer 2 whatever the kernel's bridge filtering.
func EnsureCNINetwork(ctx context.Context, run Runner, cli, confDir string, pool netip.Prefix) error {
	if _, err := run(ctx, "", cli, "network", "inspect", Network); err != nil {
		args, err := createArgs(ctx, run, pool)
		if err != nil {
			return err
		}
		if out, err := run(ctx, "", cli, args...); err != nil {
			return fmt.Errorf("create network %s: %w: %s", Network, err, strings.TrimSpace(out))
		}
	}
	return isolateBridge(filepath.Join(confDir, "nerdctl-"+Network+".conflist"))
}

// isolateBridge rewrites the bridge plugin of a CNI configuration, leaving
// everything else as it is.
func isolateBridge(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the configuration of network %s: %w", Network, err)
	}
	var conf map[string]any
	if err := json.Unmarshal(data, &conf); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	plugins, _ := conf["plugins"].([]any)
	for _, p := range plugins {
		plugin, ok := p.(map[string]any)
		if !ok || plugin["type"] != "bridge" {
			continue
		}
		if plugin["bridge"] == Bridge && plugin["portIsolation"] == true {
			return nil
		}
		plugin["bridge"], plugin["portIsolation"] = Bridge, true
		out, err := json.MarshalIndent(conf, "", "  ")
		if err != nil {
			return err
		}
		// The temporary name is not one CNI loads.
		tmp := path + ".gpuworks-tmp"
		err = errors.Join(os.WriteFile(tmp, out, 0o644), os.Rename(tmp, path))
		if err != nil {
			_ = os.Remove(tmp)
		}
		return err
	}
	return fmt.Errorf("network %s has no bridge in %s: remove it", Network, path)
}
