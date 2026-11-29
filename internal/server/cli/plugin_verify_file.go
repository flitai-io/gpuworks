package cli

import (
	"fmt"
	"io"
	"os"

	"gpuworks.ai/gpuworks/internal/server/extpkg"
	"gpuworks.ai/gpuworks/internal/server/extpkg/archive"
	"gpuworks.ai/gpuworks/internal/server/extpkg/trust"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// pluginVerifyFile verifies the signed artifact before provisioning a runtime.
func (o Options) pluginVerifyFile(args []string, stdout io.Writer) error {
	fs, paths := pluginFlags("verify-file")
	fs.SetOutput(io.Discard)
	pkg := fs.String("file", "", "package file")
	id := fs.String("id", "", "expected signed package ID")
	version := fs.String("version", "", "expected signed package version")
	site := fs.Bool("site", false, "read the installation database for current trust decisions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *pkg == "" || !extapi.ValidPackageID(*id) || *version == "" {
		return fmt.Errorf("usage: gpuworks plugin verify-file --file PKG.gwpkg --id ID --version VERSION [--site | --data DIR | --db PATH] [--config server.yaml]")
	}
	input, err := os.Open(*pkg)
	if err != nil {
		return err
	}
	defer input.Close()
	contents, err := archive.Read(input, archive.Discard{}, archive.DefaultLimits())
	if err != nil {
		return err
	}
	cfg, err := paths.plugins()
	if err != nil {
		return err
	}
	issuers, policy, err := extpkg.HostConfig(cfg)
	if err != nil {
		return err
	}
	var set *trust.Set
	if *site || paths.db != "" || paths.data != "" {
		paths.resolve()
		err = store.ViewPluginDatabase(paths.db, func(db *store.Store) error {
			var loadErr error
			set, loadErr = trust.Load(db, o.pluginRoots(), issuers)
			return loadErr
		})
	} else {
		set, err = trust.New(o.pluginRoots(), issuers, trust.Persisted{})
	}
	if err != nil {
		return err
	}
	verifier := extpkg.Verifier{Trust: set, Policy: policy, Offered: extpkg.Capabilities(), Platform: extpkg.HostPlatform(), Isolation: extpkg.HostIsolation()}
	verified, err := verifier.Verify(contents, extpkg.Install)
	if err != nil {
		return err
	}
	m := verified.Manifest
	if m.ID != *id || m.Version != *version {
		return fmt.Errorf("signed package identity %s %s does not match expected %s %s", m.ID, m.Version, *id, *version)
	}
	fmt.Fprintf(stdout, "%s %s verifies (publisher %s, %s trust)\n", m.ID, m.Version, m.Publisher, verified.Trust)
	return nil
}
