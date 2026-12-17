package app

import (
	"bytes"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
	"gpuworks.ai/gpuworks/internal/version"
)

const onlineImageCatalog = `{"schema_version":3,"catalog_version":"2026-10-11.0nl1ne00","series":[{"name":"vLLM · CUDA","engine":"vllm","purpose":"inference","framework":"cuda","versions":[` +
	`{"name":"cuda13.0-vllm0.99.0-r1","image_ref":"gpuworks/gpuworks-runner:cuda13.0-vllm0.99.0-r1","engine_version":"0.99.0","framework_version":"13.0","arch":"multi"}]}]}`

// The official catalogs are last-import-wins (ADR 0040): a restart of the same
// build keeps an online update, and only a new build brings its embedded
// catalogs back.
func TestEmbeddedCatalogsApplyOncePerBuild(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cache, err := packages.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	saved := version.Version
	t.Cleanup(func() { version.Version = saved })
	seedCatalog, err := imagecatalog.Seed()
	if err != nil {
		t.Fatal(err)
	}
	embeddedDigest := func() string {
		_, digest, _, err := seed.Published()
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}()
	start := func() bool {
		t.Helper()
		embedded, err := startEmbeddedCatalogs(st, log)
		if err != nil {
			t.Fatal(err)
		}
		if err := embedded.finish(st, cache); err != nil {
			t.Fatal(err)
		}
		return embedded.due
	}
	state := func() store.OfficialCatalogState {
		t.Helper()
		got, err := st.OfficialCatalogState()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	upstreamDigest := func() string {
		t.Helper()
		digest, err := st.UpstreamInferencePackageDigest()
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}

	version.Version = "rel-1"
	if !start() {
		t.Fatal("a fresh database must apply the embedded catalogs")
	}
	if got := state(); got.SeededBuild != version.String() || got.ImageCatalogVersion != seedCatalog.CatalogVersion {
		t.Fatalf("state after the first start = %+v", got)
	}
	if upstreamDigest() != embeddedDigest {
		t.Fatalf("upstream templates are not the embedded package")
	}

	// An online update of both catalogs.
	if _, err := imagecatalog.ImportManifest(st, []byte(onlineImageCatalog)); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordImageCatalogImport("2026-10-11.0nl1ne00", false); err != nil {
		t.Fatal(err)
	}
	online := strings.Repeat("ab", 32)
	if err := st.DB().Model(&store.InferenceSpecRow{}).Where("source = ?", "upstream").Update("package_digest", online).Error; err != nil {
		t.Fatal(err)
	}

	if start() {
		t.Fatal("a restart of the same build must not apply the embedded catalogs again")
	}
	if got := state().ImageCatalogVersion; got != "2026-10-11.0nl1ne00" {
		t.Fatalf("image catalog after a restart = %s", got)
	}
	if _, err := st.ImageByRef("gpuworks/gpuworks-runner:cuda13.0-vllm0.99.0-r1"); err != nil {
		t.Fatalf("the online image catalog was rolled back: %v", err)
	}
	if upstreamDigest() != online {
		t.Fatal("the online template catalog was rolled back")
	}

	version.Version = "rel-2"
	if !start() {
		t.Fatal("a new build must apply its embedded catalogs")
	}
	if got := state(); got.SeededBuild != version.String() || got.ImageCatalogVersion != seedCatalog.CatalogVersion {
		t.Fatalf("state after the upgrade = %+v", got)
	}
	if upstreamDigest() != embeddedDigest {
		t.Fatal("the upgrade did not bring the embedded templates back")
	}
}

// An unreadable official_catalogs record (from an older build, a restore or
// a direct database edit) must not keep every member from starting: the
// start treats it as absent, applies the embedded catalogs and records them
// in its place.
func TestEmbeddedCatalogsReplaceAnUnreadableRecord(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const unreadable = "not-json-secret-value"
	if err := st.SetSetting(store.SettingOfficialCatalogs, unreadable); err != nil {
		t.Fatal(err)
	}
	cache, err := packages.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	embedded, err := startEmbeddedCatalogs(st, slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatalf("start over an unreadable record: %v", err)
	}
	if !embedded.due {
		t.Fatal("an unreadable record must apply the embedded catalogs")
	}
	// The operator is told an import is being pulled back, by the key's
	// name and not its value.
	warning := ""
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, "official catalogs record is unreadable") {
			warning = line
		}
	}
	if !strings.Contains(warning, "setting=official_catalogs") {
		t.Fatalf("no warning naming the setting; log:\n%s", logged.String())
	}
	if strings.Contains(logged.String(), unreadable) {
		t.Fatalf("the unreadable value was logged:\n%s", logged.String())
	}
	if err := embedded.finish(st, cache); err != nil {
		t.Fatal(err)
	}
	seedCatalog, err := imagecatalog.Seed()
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.OfficialCatalogState()
	if err != nil || got.SeededBuild != version.String() || got.ImageCatalogVersion != seedCatalog.CatalogVersion {
		t.Fatalf("state after the start = %+v %v", got, err)
	}
}

// A site may have imported and tuned a single-host profile before upgrading.
// Install its missing peer and keep the existing row and its image intact.
func TestOAMFieldProfilesOnFreshInstallAndUpgrade(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cache, err := packages.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := SyncFieldInferenceCatalog(st, cache); err != nil {
		t.Fatal(err)
	}

	profiles := map[string][]string{
		"qwen/qwen3-0.6b":         {"bf16-vllm-kunlun-oam-qwen06-single-card", "bf16-vllm-kunlun-oam-qwen06-single-host", "bf16-vllm-kunlun-oam-qwen06-two-host", "bf16-vllm-kunlun-oam-docker-vf24-r3"},
		"qwen/qwen3.8-flash-next": {"bf16-vllm-kunlun-oam-tp8-piecewise-r2"},
		"zai-org/glm-5.3-flash":   {"kunlun-oam-tp8-moe-w8a8-mtp4-256k", "kunlun-oam-tp8-moe-w8a8-mtp4-256k-two-host"},
	}
	read := func(modelID, name string) store.InferenceSpecRow {
		t.Helper()
		model, err := st.InferenceModelByModelID(modelID)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range model.Specs {
			if spec.Source == "user" && spec.Name == name {
				if _, err := cache.Load(spec.PackageDigest); err != nil {
					t.Fatal(err)
				}
				return spec
			}
		}
		t.Fatalf("missing field profile %s/%s", modelID, name)
		return store.InferenceSpecRow{}
	}
	const deepseek = "baidu-aicapx/deepseek-v4.1-flash-1017-w4a8-int4-dynamic"
	const dsSpec = "w4a8-sglang-kunlun-oam-tp8-dspark-512k"
	ds := read(deepseek, dsSpec)
	if ds.Image != "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r1" {
		t.Fatalf("unexpected DeepSeek image %q", ds.Image)
	}
	ds.Image = "example.test/site:dspark"
	if err := st.ImportUserInferenceCatalog([]store.InferenceModel{{ModelID: deepseek, Specs: []store.InferenceSpecRow{ds}}}, true); err != nil {
		t.Fatal(err)
	}
	for id, names := range profiles {
		for _, name := range names {
			read(id, name)
		}
	}
	const id = "qwen/qwen3-0.6b"
	const one = "bf16-vllm-kunlun-oam-qwen06-single-card"
	const vf24 = "bf16-vllm-kunlun-oam-docker-vf24-r3"
	for _, name := range profiles[id] {
		if got := read(id, name).Image; got != "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3" {
			t.Fatalf("unexpected P800 image for %s: %s", name, got)
		}
	}
	checkVF48IsManual := func() {
		t.Helper()
		model, err := st.InferenceModelByModelID(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range model.Specs {
			if spec.Name == "bf16-vllm-kunlun-oam-docker-vf48-r3" {
				t.Fatal("the diagnostic VF48 profile requires an explicit import")
			}
		}
	}
	checkVF48IsManual()

	const flash = "qwen/qwen3.8-flash-next"
	const publicFlash = "bf16-vllm-kunlun-oam-tp8-piecewise-r2"
	retiredFlash := []string{"kunlun-oam-tp8-dense-mtp3-256k", "kunlun-oam-tp8-dense-mtp3-256k-two-host"}
	flashModel, err := st.InferenceModelByModelID(flash)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range flashModel.Specs {
		if slices.Contains(retiredFlash, spec.Name) {
			t.Fatalf("fresh install added retired Flash-Next profile %s", spec.Name)
		}
	}
	// A preview install and a manual import both wrote user specs. A site
	// may still use these names for its own validated images.
	siteFlash := make(map[string]store.InferenceSpecRow, len(retiredFlash))
	for _, name := range retiredFlash {
		spec := read(flash, publicFlash)
		spec.ID = 0
		spec.Name = name
		spec.Image = "example.test/site:" + name
		if err := st.ImportUserInferenceCatalog([]store.InferenceModel{{ModelID: flash, Specs: []store.InferenceSpecRow{spec}}}, false); err != nil {
			t.Fatal(err)
		}
		siteFlash[name] = read(flash, name)
	}

	tuned := read(id, one)
	tuned.Image = "example.test/site:tuned"
	if err := st.ImportUserInferenceCatalog([]store.InferenceModel{{ModelID: id, Specs: []store.InferenceSpecRow{tuned}}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteUserInferenceSpec(id, vf24); err != nil {
		t.Fatal(err)
	}
	if err := SyncFieldInferenceCatalog(st, cache); err != nil {
		t.Fatal(err)
	}
	if got := read(id, one); got.ID != tuned.ID || got.Image != tuned.Image {
		t.Fatalf("site profile changed: id=%d image=%q", got.ID, got.Image)
	}
	read(id, vf24)
	checkVF48IsManual()
	if got := read(deepseek, dsSpec); got.ID != ds.ID || got.Image != ds.Image || got.PackageDigest != ds.PackageDigest {
		t.Fatalf("site DeepSeek profile changed: id=%d image=%q digest=%q", got.ID, got.Image, got.PackageDigest)
	}
	for name, want := range siteFlash {
		if got := read(flash, name); got.ID != want.ID || got.Image != want.Image || got.PackageDigest != want.PackageDigest {
			t.Fatalf("site Flash-Next profile %s changed: id=%d image=%q digest=%q", name, got.ID, got.Image, got.PackageDigest)
		}
	}
}
