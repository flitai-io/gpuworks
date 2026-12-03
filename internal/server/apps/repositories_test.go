package apps

import (
	"archive/tar"
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// repoServer is a static file server holding a repository's files, which
// the test replaces as a publisher does.
type repoServer struct {
	mu    sync.Mutex
	files appindex.MemFS
	srv   *httptest.Server
}

func newRepoServer(t *testing.T, files appindex.MemFS) *repoServer {
	t.Helper()
	rs := &repoServer{files: files}
	rs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		data, ok := rs.files[strings.TrimPrefix(r.URL.Path, "/apps/")]
		rs.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(rs.srv.Close)
	return rs
}

func (rs *repoServer) publish(files appindex.MemFS) {
	rs.mu.Lock()
	rs.files = files
	rs.mu.Unlock()
}

func (rs *repoServer) url() string { return rs.srv.URL + "/apps/index.json" }

// withRepositories gives the rig's service a cache of indexes and the
// client the repository server answers.
func (r *rig) withRepositories(t *testing.T, client *http.Client) {
	t.Helper()
	cache, err := apprepo.NewCache(t.TempDir(), accelerator.KnownVendors())
	if err != nil {
		t.Fatal(err)
	}
	r.svc.indexes, r.svc.httpClient, r.svc.platform = cache, client, "v26.12.0"
}

// gatewayApp is hello at version with gateway access.
func gatewayApp(version string) string {
	return strings.Replace(webApp("hello", version, version), "      web: {}\n", "      web: {}\n      gateway: true\n", 1)
}

// An added repository is read once on add and on each refresh; what it
// offers is listed with what is installed, installing a version is an
// install with grants recording the repository, a newer version shows as
// an update of the installed app, and upgrading through the index keeps
// the older version to roll back to. Nothing is upgraded by a refresh.
func TestARepositoryOffersInstallsAndUpdates(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	rs := newRepoServer(t, indexOf(t, map[string]string{"hello": webApp("hello", "0.2.0", "0.2.0")}))
	r.withRepositories(t, rs.srv.Client())
	repo, err := r.svc.AddRepository(t.Context(), dto.AppRepositoryCreateRequest{Name: "lab", URL: rs.url()})
	if err != nil || repo.Kind != approw.RepositoryKindExtra || repo.Apps != 1 || !repo.Cached || repo.Serial != 1 || repo.Error != nil {
		t.Fatalf("add = %+v %v", repo, err)
	}
	available, err := r.svc.Available(t.Context())
	if err != nil || len(available.Items) != 1 || available.Items[0].Repository != "lab" || available.Items[0].Installed != nil ||
		!available.Items[0].Versions[0].Installable || available.Items[0].Versions[0].Images[0].Ref != "example/hello:0.2.0" ||
		available.Items[0].Action != "install" || available.Items[0].Target != "0.2.0" {
		t.Fatalf("available = %+v %v", available, err)
	}
	preview, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Repository: "lab", App: "hello"})
	if err != nil || !preview.Changes.New || preview.App.Version != "0.2.0" || preview.App.Changelog == nil {
		t.Fatalf("preview = %+v %v", preview, err)
	}
	res, problems, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "lab", App: "hello", Version: "0.2.0", Grants: []string{}})
	if err != nil || len(problems) > 0 || !res.Created || res.App.Origin != approw.OriginIndex || res.App.Repository != "lab" || res.App.Source != approw.SourceImported {
		t.Fatalf("install = %+v %v %v", res.App, problems, err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "hello"})

	// The publisher releases 0.3.0, which asks for gateway access.
	base := indexOf(t, map[string]string{"hello": webApp("hello", "0.2.0", "0.2.0")})
	rs.publish(buildOver(t, base, map[string]string{"hello": gatewayApp("0.3.0")}))
	if repo, err = r.svc.RefreshRepository(t.Context(), "lab"); err != nil || repo.Serial != 2 {
		t.Fatalf("refresh = %+v %v", repo, err)
	}
	if app, _ := r.st.AppByName("hello"); app.Version != "0.2.0" {
		t.Fatal("a refresh upgraded the app")
	}
	if entry := catalogEntryOf(t, r, "hello"); entry.UpdateAvailable == nil || entry.UpdateAvailable.Version != "0.3.0" || entry.UpdateAvailable.Repository != "lab" {
		t.Fatalf("update available = %+v", entry.UpdateAvailable)
	}
	if available, _ := r.svc.Available(t.Context()); available.Items[0].Action != "upgrade" || available.Items[0].Target != "0.3.0" {
		t.Fatalf("available after the release = %+v", available.Items[0])
	}
	preview, err = r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Repository: "lab", App: "hello", Version: "0.3.0"})
	if err != nil || preview.Changes.Version.Kind != versionUpgrade || strings.Join(preview.Changes.CapabilitiesAdded, ",") != appspec.CapGateway {
		t.Fatalf("upgrade preview = %+v %v", preview.Changes, err)
	}
	if _, _, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "lab", App: "hello", Version: "0.3.0", Grants: []string{}}); productCode(err) != messages.ErrorAppGrantsMissing {
		t.Fatalf("an upgrade that adds a permission without it: %v", err)
	}
	res, _, err = r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "lab", App: "hello", Version: "0.3.0", Grants: []string{appspec.CapGateway}})
	if err != nil || res.App.Version != "0.3.0" || res.Recreated != 1 || res.App.UpdateAvailable != nil {
		t.Fatalf("upgrade = %+v %v", res, err)
	}
	if spec := r.renders(t, inst.ID); spec.Image != "example/hello:0.3.0" {
		t.Fatalf("instance runs %s", spec.Image)
	}
	if res, _, err := r.svc.Rollback(t.Context(), "hello", dto.AppRollbackRequest{Version: "0.2.0"}); err != nil || res.App.Version != "0.2.0" || res.App.Repository != "lab" {
		t.Fatalf("rollback = %+v %v", res.App, err)
	}
	if _, _, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "lab", App: "hello", Version: "9.9.9", Grants: []string{}}); productCode(err) != messages.ErrorAppIndexVersionNotFound {
		t.Fatalf("missing version: %v", err)
	}
	if _, _, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "nowhere", App: "hello", Grants: []string{}}); productCode(err) != messages.ErrorAppRepositoryNotFound {
		t.Fatalf("missing repository: %v", err)
	}
	// Images of installed versions are in the image catalog.
	if row, err := r.st.ResolveImageRef("example/hello:0.3.0"); err != nil || row.Source != "custom" {
		t.Fatalf("image row %+v %v", row, err)
	}
}

// buildOver is the index of composes built over base, as a publisher's
// next release keeps the earlier versions.
func buildOver(t *testing.T, base appindex.MemFS, composes map[string]string) appindex.MemFS {
	t.Helper()
	dir := t.TempDir()
	for name, compose := range composes {
		writeApp(t, dir, name, compose)
	}
	files, _, err := appindex.Build(dir, appindex.BuildOptions{Known: accelerator.KnownVendors(), Base: base})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A refresh that fails keeps the index the server has and records why; a
// lower serial is not taken back; a version this platform cannot install
// is listed with its reason; deleting a repository leaves what was
// installed from it.
func TestRepositoryRefreshFailuresAndRemoval(t *testing.T) {
	r := newRig(t)
	needs := strings.Replace(webApp("hello", "1.0.0", "1"), "  version: \"1.0.0\"\n", "  version: \"1.0.0\"\n  requires: {platform: \">=27.1\"}\n", 1)
	first := indexOf(t, map[string]string{"hello": webApp("hello", "0.2.0", "0.2.0")})
	rs := newRepoServer(t, first)
	r.withRepositories(t, rs.srv.Client())
	if _, err := r.svc.AddRepository(t.Context(), dto.AppRepositoryCreateRequest{Name: "lab", URL: rs.url()}); err != nil {
		t.Fatal(err)
	}
	second := buildOver(t, first, map[string]string{"hello": needs})
	rs.publish(second)
	if _, err := r.svc.RefreshRepository(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	available, _ := r.svc.Available(t.Context())
	v := available.Items[0].Versions[0]
	if v.Version != "1.0.0" || v.Installable || v.Reason == nil || v.Reason.Code != messages.ErrorAppNeedsNewerPlatform || v.Requires != ">=27.1" {
		t.Fatalf("too new = %+v", v)
	}
	if _, _, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "lab", App: "hello", Version: "1.0.0", Grants: []string{}}); productCode(err) != messages.ErrorAppNeedsNewerPlatform {
		t.Fatalf("install too new: %v", err)
	}
	// A tampered file: refused, recorded, the verified index kept.
	tampered := appindex.MemFS{}
	for k, v := range second {
		tampered[k] = v
	}
	tampered["hello/0.2.0/compose.yaml"] = append([]byte("# changed\n"), second["hello/0.2.0/compose.yaml"]...)
	rs.publish(tampered)
	if _, err := r.svc.RefreshRepository(t.Context(), "lab"); productCode(err) != appindex.CodeChecksum {
		t.Fatalf("tampered: %v", err)
	}
	repos, _ := r.svc.Repositories(t.Context())
	lab := repos[len(repos)-1]
	if lab.Error == nil || lab.Error.Code != appindex.CodeChecksum || lab.Serial != 2 || !lab.Cached {
		t.Fatalf("after a failed refresh = %+v", lab)
	}
	// The source answers an older index.
	rs.publish(first)
	if _, err := r.svc.RefreshRepository(t.Context(), "lab"); productCode(err) != messages.ErrorAppIndexSerialOlder {
		t.Fatalf("older serial: %v", err)
	}
	rs.srv.Close()
	if _, err := r.svc.RefreshRepository(t.Context(), "lab"); productCode(err) != messages.ErrorAppRepositoryUnreachable {
		t.Fatalf("offline: %v", err)
	}
	if _, _, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: "lab", App: "hello", Version: "0.2.0", Grants: []string{}}); err != nil {
		t.Fatalf("install from the kept index while the source is down: %v", err)
	}
	for _, bad := range []dto.AppRepositoryCreateRequest{{Name: "lab", URL: "https://other.example/index.json"}, {Name: "Bad", URL: rs.url()},
		{Name: "official", URL: rs.url()}, {Name: "ftp", URL: "ftp://x/index.json"}} {
		if _, err := r.svc.AddRepository(t.Context(), bad); productCode(err) != messages.ErrorAppRepositoryExists && productCode(err) != messages.ErrorAppRepositoryInvalid {
			t.Fatalf("add %+v: %v", bad, err)
		}
	}
	if err := r.svc.DeleteRepository(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.DeleteRepository(t.Context(), "official"); productCode(err) != messages.ErrorAppRepositoryNotFound {
		t.Fatalf("delete official: %v", err)
	}
	if app, err := r.st.AppByName("hello"); err != nil || app.Repository != "lab" {
		t.Fatalf("the installed app went with its repository: %+v %v", app, err)
	}
}

func bundleOf(t *testing.T, files appindex.MemFS) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := appindex.WriteBundle(&buf, files); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The official repository takes a bundle (what its channel publishes, or
// an administrator uploads offline); a bundle that is not one, or holds a
// path outside it, is refused with its code and changes nothing; an app
// from it moves a built-in app, granted only what the request grants.
func TestOfficialRepositoryTakesBundles(t *testing.T) {
	r := newRig(t)
	r.withRepositories(t, nil)
	if err := r.seed(t, map[string]string{"hello": webApp("hello", "0.2.0", "0.2.0")}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		raw  []byte
		code string
	}{
		"not a bundle": {[]byte("hello"), appindex.CodeBundle},
		"traversal": {func() []byte {
			var buf bytes.Buffer
			tw := tar.NewWriter(&buf)
			_ = tw.WriteHeader(&tar.Header{Name: "index.json", Typeflag: tar.TypeReg, Size: 2})
			_, _ = tw.Write([]byte("{}"))
			_ = tw.WriteHeader(&tar.Header{Name: "../../etc/cron.d/x", Typeflag: tar.TypeReg, Size: 1})
			_, _ = tw.Write([]byte("x"))
			_ = tw.Close()
			return buf.Bytes()
		}(), appindex.CodePath},
		"bad index": {bundleOf(t, appindex.MemFS{"index.json": []byte(`{"format":9}`)}), appindex.CodeFormat},
	} {
		if _, err := r.svc.ApplyRepositoryBundle(t.Context(), approw.RepositoryOfficial, c.raw); productCode(err) != c.code {
			t.Fatalf("%s: %v, want %s", name, err, c.code)
		}
	}
	repo, err := r.svc.ApplyRepositoryBundle(t.Context(), approw.RepositoryOfficial,
		bundleOf(t, buildOver(t, indexOf(t, map[string]string{"hello": webApp("hello", "0.2.0", "0.2.0")}), map[string]string{"hello": gatewayApp("0.4.0")})))
	if err != nil || repo.Apps != 1 || repo.Error != nil {
		t.Fatalf("apply = %+v %v", repo, err)
	}
	if entry := catalogEntryOf(t, r, "hello"); entry.UpdateAvailable == nil || entry.UpdateAvailable.Repository != approw.RepositoryOfficial {
		t.Fatalf("a built-in app's update from the official repository = %+v", entry.UpdateAvailable)
	}
	res, _, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: approw.RepositoryOfficial, App: "hello", Version: "0.4.0", Grants: []string{appspec.CapGateway}})
	if err != nil || res.App.Source != approw.SourceBuiltin || res.App.Version != "0.4.0" || res.App.Origin != approw.OriginIndex {
		t.Fatalf("move a built-in app ahead = %+v %v", res.App, err)
	}
	if _, err := r.svc.ApplyRepositoryBundle(t.Context(), "nothing", nil); productCode(err) != messages.ErrorAppRepositoryNotFound {
		t.Fatalf("unknown repository: %v", err)
	}
}
