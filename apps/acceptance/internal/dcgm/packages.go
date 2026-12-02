package dcgm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Version is the DCGM release the job installs: its Debian packages for
// Ubuntu 24.04 from NVIDIA's CUDA repository. NVIDIA's DCGM source is
// Apache-2.0, but the binary packages are under the NVIDIA Data Center GPU
// Manager License, which does not allow redistributing them: the image
// does not carry them. The job fetches them from NVIDIA (or the mirror the
// DCGM_REPO parameter names) on its first run, checks each against the
// digest pinned here, keeps them in the app's data directory for later
// runs and unpacks them into the job's container.
const Version = "4.8.0-2"

// DefaultRepo is NVIDIA's CUDA repository for Ubuntu 24.04 on x86_64.
const DefaultRepo = "https://developer.download.nvidia.com/compute/cuda/repos/ubuntu2404/x86_64"

// Package is one pinned package file and its SHA-256.
type Package struct {
	File   string
	SHA256 string
}

// Packages are what `dcgmi diag` needs: the library, the client and host
// engine, the modules the host engine loads (diag depends on config;
// nvswitch, sysmon, health, policy and introspect are loaded for every
// diag), and the CUDA 12 diagnostic plugins. The CUDA libraries those
// plugins load (cuBLAS) come from the image, not from DCGM's own
// multi-gigabyte cuBLAS packages.
var Packages = []Package{
	{"libdcgm_4.8.0-2_amd64.deb", "c1a7eb1d5813ba02b3c41a14e52aed27ce6e239ba7764166b25e3aea27c91e17"},
	{"dcgmi_4.8.0-2_amd64.deb", "86040a9e3d957786260b8cc33ca59467c8fa3bb3dd0f943a4768ca1b94956504"},
	{"nv-hostengine_4.8.0-2_amd64.deb", "520e05fe91269eacf2ec3231219b8fbb26b095209f686ed7572a4b40df6ced03"},
	{"datacenter-gpu-manager-4-module-diag_4.8.0-2_amd64.deb", "2fb1e407c6e945ac0547a60402489afd89c32bcfc740f18c6f358617e67837fa"},
	{"datacenter-gpu-manager-4-module-config_4.8.0-2_amd64.deb", "af7c2293cd11a07b7f7ee20b5d610fa78ef8dfef16923c4423e57e85466b8034"},
	{"datacenter-gpu-manager-4-module-sysmon_4.8.0-2_amd64.deb", "38f4ad8d82c3839e7f6c060ceef9427373f56d9e348ba1e923f5316b11e04e18"},
	{"datacenter-gpu-manager-4-module-nvswitch_4.8.0-2_amd64.deb", "3b26fb12882729dbbf4523b185256b71bf1fcb033044a277026f3d518cfedcbd"},
	{"datacenter-gpu-manager-4-module-health_4.8.0-2_amd64.deb", "1e93af6b968e34389990d70b171ab7bfdf240af79269742bc3957d21943a602c"},
	{"datacenter-gpu-manager-4-module-policy_4.8.0-2_amd64.deb", "d799fb958bcce57814047927e435f82b8d9ba96df9985ac65cf2af6c22a96d17"},
	{"datacenter-gpu-manager-4-module-introspect_4.8.0-2_amd64.deb", "89228320e229f603902320e744224243b40c7577d36f115d38c9e80fcdac9683"},
	{"datacenter-gpu-manager-4-cuda12_4.8.0-2_amd64.deb", "634486e50ab78128362e9be1962701ddb2b381860616deccf3593134a55dcd20"},
}

// maxPackageBytes bounds one download.
const maxPackageBytes = 64 << 20

// Fetcher keeps the pinned packages in Dir, downloading what is missing
// from Repo.
type Fetcher struct {
	Dir  string
	Repo string
	HTTP *http.Client
	Logf func(format string, args ...any)
}

// Ensure returns the local paths of every package, downloading and
// checking the ones not yet in Dir (or whose digest does not match).
func (f Fetcher) Ensure(ctx context.Context) ([]string, error) {
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return nil, err
	}
	client := f.HTTP
	if client == nil {
		// The platform gives the job the node's proxy in the environment.
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	var paths []string
	for _, p := range Packages {
		path := filepath.Join(f.Dir, p.File)
		if sum, err := fileSHA256(path); err == nil && sum == p.SHA256 {
			paths = append(paths, path)
			continue
		}
		if f.Logf != nil {
			f.Logf("fetch %s/%s", f.Repo, p.File)
		}
		if err := f.download(ctx, client, p, path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func (f Fetcher) download(ctx context.Context, client *http.Client, p Package, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.Repo+"/"+p.File, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", p.File, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", p.File, resp.StatusCode)
	}
	tmp, err := os.CreateTemp(f.Dir, "."+p.File+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxPackageBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download %s: %w", p.File, err)
	}
	if n > maxPackageBytes {
		return fmt.Errorf("download %s: larger than %d bytes", p.File, maxPackageBytes)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != p.SHA256 {
		return fmt.Errorf("download %s: SHA-256 %s, want %s", p.File, got, p.SHA256)
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
