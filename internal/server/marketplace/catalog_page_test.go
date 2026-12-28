package marketplace

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	ic "gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/store/marketstate"
)

type catalogCopies struct {
	*store.Store
	local []marketstate.CommunityCurrent
}

func (s catalogCopies) CommunityCopies(context.Context) ([]marketstate.CommunityCurrent, error) {
	return s.local, nil
}

type catalogInventory struct {
	deployment.CommunityInventory
	cards []chipmatch.GPU
}

func (i *catalogInventory) CatalogGPUs(context.Context) ([]chipmatch.GPU, error) { return i.cards, nil }

func checkCatalogError(t *testing.T, err error, want string) {
	t.Helper()
	var e *messages.ProductError
	if !errors.As(err, &e) || e.Code() != want {
		t.Fatalf("want %s, got %v", want, err)
	}
}

func TestCommunityCatalogOperations(t *testing.T) {
	db := testDB(t, ":memory:")
	s := testService(t, db)
	loadCatalog(t, s)
	chat := `{"operations":[{"type":"openai.chat"},{"type":"openai.chat"},{"type":"openai.completions"}]}`
	spec := func(name, engine, api string) store.InferenceSpecRow {
		return store.InferenceSpecRow{Name: name, Engine: engine, Image: "model:v1", Quantization: "BF16",
			WeightSources: "[]", GPUs: "{}", APIContract: api}
	}
	check(t, db.ReconcileInferenceCatalog([]store.InferenceModel{
		{ModelID: "qwen/qwen3-8b", Specs: []store.InferenceSpecRow{
			spec("bf16-vllm-nvidia-general", "vLLM", chat),
			spec("h20-bf16-vllm", "vllm", chat),
		}},
		{ModelID: "baai/bge-reranker-v2-m3", Specs: []store.InferenceSpecRow{
			spec("bf16-callable-hygon-6764e369", "callable", `{"routes":[{}]}`),
		}},
	}))
	copies := &catalogCopies{Store: db}
	p := NewPreviews(s, copies, &catalogInventory{})
	read := func(q dto.CommunityCatalogQuery) dto.CommunityCatalogPage {
		t.Helper()
		page, err := p.CatalogPage(t.Context(), q, dto.CommunityCatalogAccess{})
		check(t, err)
		return page
	}
	q := dto.CommunityCatalogQuery{Limit: 1}
	all := read(q)
	if all.Total != 4 || !maps.Equal(all.OperationCounts, map[string]int{"openai.chat": 1, "openai.completions": 1, "other": 1}) {
		t.Fatalf("count distinct plans across pages, excluding community namesakes: %+v", all)
	}
	q.Operations = []string{"openai.chat", "openai.completions"}
	if got := read(q); got.Total != 1 || got.Items[0].Source != "official" || got.OperationCounts["other"] != 1 || !maps.Equal(got.ProviderCounts, all.ProviderCounts) {
		t.Fatalf("operation union and independent counts: %+v", got)
	}
	q.Providers = []string{"baai"}
	if got := read(q); got.Total != 0 || !maps.Equal(got.OperationCounts, map[string]int{"other": 1}) {
		t.Fatalf("operation counts under a provider: %+v", got)
	}
	q.Providers = nil
	q.Engines = []string{"callable"}
	if got := read(q); got.Total != 0 || !maps.Equal(got.ProviderCounts, all.ProviderCounts) ||
		!maps.Equal(got.GPUVendorCounts, all.GPUVendorCounts) || !maps.Equal(got.OperationCounts, all.OperationCounts) {
		t.Fatalf("engine or model type moved an earlier filter: %+v", got)
	}
	q.Engines = nil
	q.Sources = []string{"community"}
	row := read(dto.CommunityCatalogQuery{Limit: 1, Sources: q.Sources}).Items[0]
	copies.local = []marketstate.CommunityCurrent{{HubID: row.Hub, PlanID: row.PlanID, ReleaseID: row.ReleaseID, ManifestSHA: row.ManifestSHA, APIContract: chat}}
	if got := read(q); got.Total != 1 || got.Items[0].PlanID != row.PlanID {
		t.Fatalf("exact installed release: %+v", got)
	}
	copies.local[0].ManifestSHA = "other"
	if got := read(q); got.Total != 0 {
		t.Fatalf("mismatched release supplied an operation: %+v", got)
	}
}

func TestCommunityCatalogPage(t *testing.T) {
	ctx := t.Context()
	db := testDB(t, ":memory:")
	s := testService(t, db)
	loadCatalog(t, s)
	inv := &catalogInventory{cards: []chipmatch.GPU{{Name: "NVIDIA H20", Vendor: "nvidia", CC: 9}}}
	copies := &catalogCopies{Store: db}
	p := NewPreviews(s, copies, inv)
	access := dto.CommunityCatalogAccess{Nodes: true}
	read := func(q dto.CommunityCatalogQuery) dto.CommunityCatalogPage {
		t.Helper()
		page, err := p.CatalogPage(ctx, q, access)
		check(t, err)
		return page
	}
	q := dto.CommunityCatalogQuery{Limit: 1, Sources: []string{"community"}, Q: "Qwen", Engines: []string{"vLLM"}, GPUs: []string{"H20"}, CompatibleOnly: true}
	first := read(q)
	mixed := dto.CommunityCatalogQuery{Limit: 1, GPUVendors: []string{"hygon"}, GPUs: []string{"H20"}}
	h20 := read(dto.CommunityCatalogQuery{Limit: 1, GPUs: []string{"H20"}})
	if got := read(mixed); got.Total != h20.Total+1 || !maps.Equal(got.GPUVendorCounts, h20.GPUVendorCounts) {
		t.Fatalf("Hygon and H20 must be alternatives across pages: %+v", got)
	}
	if !maps.Equal(first.GPUVendorCounts, map[string]int{"nvidia": 2}) {
		t.Fatalf("wrong vendor counts across pages: %v", first.GPUVendorCounts)
	}
	hardware := q
	hardware.GPUVendors = []string{"ascend"}
	if got := read(hardware); got.Total != 2 {
		t.Fatalf("another brand excluded the selected H20: %d", got.Total)
	}
	hardware.GPUs = nil
	if got := read(hardware); got.Total != 0 || !maps.Equal(got.ProviderCounts, first.ProviderCounts) || got.GPUVendorCounts["nvidia"] != 2 {
		t.Fatalf("hardware choices must stay independent of the current hardware filter: %+v", got)
	}
	hardware.GPUVendors = []string{"nvidia"}
	hardware.GPUs = []string{"H20"}
	if got := read(hardware); got.Total != 2 {
		t.Fatalf("matching both a brand and a watched chip duplicated rows: %d", got.Total)
	}
	if !maps.Equal(first.ProviderCounts, map[string]int{"qwen": 2}) {
		t.Fatalf("counts must use all matching pages and omit other sources: %v", first.ProviderCounts)
	}
	multiple := dto.CommunityCatalogQuery{Limit: 1, Sources: []string{"community", "official"},
		Engines: []string{"callable", "vllm"}, GPUs: []string{"A100", "H20"}}
	if got := read(multiple); got.Total < 2 || got.ProviderCounts["qwen"] < 2 {
		t.Fatalf("multi-value filters lost compatible plans: %+v", got)
	}
	byProvider := dto.CommunityCatalogQuery{Limit: 1, Providers: []string{"BAAI"}}
	if got := read(byProvider); got.Total != 1 || got.Items[0].ModelKey != "baai/bge-reranker-v2-m3" ||
		!maps.Equal(got.ProviderCounts, map[string]int{"baai": 1, "qwen": 3}) {
		t.Fatalf("filtered after pagination: %+v", got)
	}
	byProvider.Sources = []string{"community"}
	if got := read(byProvider); got.Total != 0 || !maps.Equal(got.ProviderCounts, first.ProviderCounts) {
		t.Fatalf("provider/source intersection or empty options: %+v", got)
	}
	byProvider.Providers = []string{"baai", "qwen"}
	if got := read(byProvider); got.Total != 2 || got.NextCursor == nil {
		t.Fatalf("provider union lost publishers: %+v", got)
	}
	byProvider.Sources = nil
	if got := read(byProvider); got.Total != 4 {
		t.Fatalf("provider union lost plans: %+v", got)
	}
	if !slices.Equal(first.Engines, []string{"callable", "vllm"}) {
		t.Fatalf("engine choices must include other sources and pages: %v", first.Engines)
	}
	if first.Total != 2 || len(first.Items) != 1 || first.Items[0].PlanID != "P1" || first.Items[0].GPUMatch.State != "match" || first.Items[0].InstallState != "not_imported" || first.NextCursor == nil || !first.LastVerifiedAt.Equal(testNow) {
		t.Fatalf("first: %+v", first)
	}
	next := q
	next.Cursor, next.IndexRevision = *first.NextCursor, first.IndexRevision
	last := read(next)
	a, b := first.Items[0], last.Items[0]
	if got := read(dto.CommunityCatalogQuery{Limit: 100, ModelKey: a.ModelKey, Sources: []string{"community"}}); got.Total != 2 {
		t.Fatalf("related plans lost a publisher: %+v", got)
	}
	if got := read(dto.CommunityCatalogQuery{Limit: 100, ModelKey: "qwen"}); got.Total != 0 {
		t.Fatalf("partial key matched: %+v", got)
	}
	if last.NextCursor != nil || b.PlanID != "P2" || b.PublisherID == a.PublisherID || b.SpecName != a.SpecName || b.ModelKey != a.ModelKey {
		t.Fatalf("second: %+v", last)
	}
	copies.local = []marketstate.CommunityCurrent{
		{HubID: a.Hub, PlanID: a.PlanID, PublisherID: a.PublisherID, ModelKey: a.ModelKey, CopyID: "A", ManifestSHA: a.ManifestSHA, ReleaseID: a.ReleaseID},
		{HubID: b.Hub, PlanID: b.PlanID, PublisherID: b.PublisherID, ModelKey: b.ModelKey, CopyID: "B", ManifestSHA: "older", ReleaseID: "older"},
		{HubID: "elsewhere", PlanID: b.PlanID, CopyID: "C"},
	}
	if row := read(q).Items[0]; row.InstallState != "imported" || row.Local.CopyID != "A" {
		t.Fatalf("same: %+v", row)
	}
	if row := read(next).Items[0]; row.InstallState != "update_available" || row.Local.CopyID != "B" {
		t.Fatalf("update: %+v", row)
	}
	for _, change := range []func(*dto.CommunityCatalogQuery){
		func(x *dto.CommunityCatalogQuery) { x.Q = "another" },
		func(x *dto.CommunityCatalogQuery) { x.ModelKey = a.ModelKey },
		func(x *dto.CommunityCatalogQuery) { x.Providers = []string{"qwen"} },
		func(x *dto.CommunityCatalogQuery) { x.Operations = []string{"openai.chat"} },
		func(x *dto.CommunityCatalogQuery) { x.Cursor = "garbage" },
		func(x *dto.CommunityCatalogQuery) { x.Limit = 0 },
		func(x *dto.CommunityCatalogQuery) { x.IndexRevision = 0 },
	} {
		bad := next
		change(&bad)
		_, err := p.CatalogPage(ctx, bad, access)
		checkCatalogError(t, err, "LIST_PAGE_INVALID")
	}
	bad := next
	bad.IndexRevision++
	_, err := p.CatalogPage(ctx, bad, access)
	checkCatalogError(t, err, messages.ErrorCommunityCatalogChanged)
	inv.cards = nil
	_, err = p.CatalogPage(ctx, next, access)
	checkCatalogError(t, err, messages.ErrorCommunityCatalogChanged)
	if got := read(q); got.Total != 0 || got.Items == nil {
		t.Fatal("compatible filter included unknown hardware or returned null items")
	}
	q.CompatibleOnly = false
	if read(q).Items[0].GPUMatch.State != "unknown" {
		t.Fatal("filter fabricated inventory")
	}
	inv.cards = []chipmatch.GPU{{Name: "NVIDIA A100", Vendor: "nvidia", CC: 8}}
	if read(q).Items[0].GPUMatch.State != "mismatch" {
		t.Fatal("mismatch hidden")
	}
	inv.cards = []chipmatch.GPU{{Name: "Lab Accelerator", Vendor: "nvidia", CC: 9}}
	detected := dto.CommunityCatalogQuery{Limit: 20, GPUs: []string{"Lab Accelerator"}}
	if got := read(detected); got.Total != 1 || got.Items[0].GPUMatch.State != "match" {
		t.Fatalf("visible chip outside planning catalog: %+v", got)
	}
	access.Nodes = false
	if got := read(detected); got.Total != 0 || !slices.Equal(got.Engines, first.Engines) {
		t.Fatalf("hidden chip or missing engine choices on an empty page: %+v", got)
	}
	if read(q).Items[0].GPUMatch.State != "unknown" {
		t.Fatal("inventory leaked")
	}
	if read(dto.CommunityCatalogQuery{Limit: 20, Sources: []string{"official"}}).Total != 2 {
		t.Fatal("official plans")
	}
	for _, f := range []dto.CommunityCatalogQuery{{Limit: 10, Sources: []string{"community"}, GPUs: []string{"A100"}}, {Limit: 10, Sources: []string{"community"}, Engines: []string{"callable"}}, {Limit: 10, Q: "not-present"}} {
		if read(f).Total != 0 {
			t.Fatalf("filter ignored: %+v", f)
		}
	}
	s.now = func() time.Time { return testNow.Add(40 * 24 * time.Hour) }
	q.Limit = 10
	expired := read(q)
	if !expired.Expired || expired.Items[1].InstallState != "unknown" || !expired.LastVerifiedAt.Equal(testNow) {
		t.Fatal("stale catalog offered an update")
	}
	_, err = p.PlanDetail(ctx, b.CommunityRelease, access)
	checkCatalogError(t, err, messages.ErrorCommunityExpired)
}

func TestCatalogPageNavigation(t *testing.T) {
	ctx := t.Context()
	db := testDB(t, ":memory:")
	s := testService(t, db)
	loadCatalog(t, s)
	p := NewPreviews(s, db, nil)
	q := dto.CommunityCatalogQuery{Limit: 1, Q: "qwen"}
	read := func() dto.CommunityCatalogPage {
		t.Helper()
		page, err := p.CatalogPage(ctx, q, dto.CommunityCatalogAccess{})
		check(t, err)
		return page
	}
	first := read()
	if first.Page != 1 || first.Total != 3 || first.PreviousCursor != nil || first.NextCursor == nil || first.LastCursor == nil {
		t.Fatalf("first page: %+v", first)
	}
	q.IndexRevision, q.Cursor = first.IndexRevision, *first.LastCursor
	last := read()
	if last.Page != 3 || last.LastCursor != nil || last.NextCursor != nil || last.PreviousCursor == nil || *last.PreviousCursor != *first.NextCursor {
		t.Fatalf("last page: %+v", last)
	}
	q.Cursor = *last.PreviousCursor
	middle := read()
	if middle.Page != 2 || middle.PreviousCursor != nil || middle.NextCursor == nil || *middle.NextCursor != *first.LastCursor {
		t.Fatalf("second page: %+v", middle)
	}
	q = dto.CommunityCatalogQuery{Limit: 2, Q: "qwen"}
	first = read()
	q.IndexRevision, q.Cursor = first.IndexRevision, *first.LastCursor
	if got := read(); got.Page != 2 || len(got.Items) != 1 || got.Items[0].PlanID != last.Items[0].PlanID {
		t.Fatalf("partial final page: %+v", got)
	}
}

func TestCatalogSearchAcrossFieldsAndDevices(t *testing.T) {
	ctx := t.Context()
	db := testDB(t, ":memory:")
	s := testService(t, db)
	loadCatalog(t, s)
	p := NewPreviews(s, db, nil)
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"  VLLM\tQwEn   BF16 ", 3},
		{"P2 qwen tensor-notes", 1},
		{"qwen 5090", 1},
		{"rtx  5090 QWEN", 1},
		{"Qwen GeForce RTX 5090", 1},
		{"qwen NVIDIA H20", 3},
		{"qwen H200", 1},
		{"qwen K100", 0},
		{"qwen 5090 callable", 0},
	} {
		page, err := p.CatalogPage(ctx, dto.CommunityCatalogQuery{Q: tc.query, Limit: 10}, dto.CommunityCatalogAccess{})
		check(t, err)
		legacy, err := s.Browse(ctx, "flitai", tc.query, nil)
		check(t, err)
		if page.Total != tc.want || len(page.Items) != tc.want || len(legacy.Plans) != tc.want {
			t.Fatalf("%q: page=%d legacy=%d want=%d", tc.query, page.Total, len(legacy.Plans), tc.want)
		}
		for i, row := range page.Items {
			if row.PlanID != legacy.Plans[i].PlanID || row.GPUMatch.State != "unknown" {
				t.Fatalf("%q: inconsistent plan or invented inventory: %+v", tc.query, row)
			}
		}
	}
	q := dto.CommunityCatalogQuery{Q: "qwen", GPUs: []string{"5090"}, Limit: 10}
	page, err := p.CatalogPage(ctx, q, dto.CommunityCatalogAccess{})
	check(t, err)
	if page.Total != 1 || page.Items[0].Source != "official" {
		t.Fatal("GPU filter missed the generic CC plan")
	}
	q.CompatibleOnly = true
	page, err = p.CatalogPage(ctx, q, dto.CommunityCatalogAccess{})
	check(t, err)
	if page.Total != 0 {
		t.Fatal("planning hardware was counted as cluster inventory")
	}
	plan := Plan{ModelKey: "qwen", TitleEN: "H200", GPUs: chipmatch.Predicate{Vendor: "nvidia", CC: ">=8.0"},
		Quantization: "bf16", Unsupported: []ic.UnsupportedGPU{{GPUs: ic.GPUSelector{Vendor: "nvidia", Name: "H200"}}}}
	if parseCatalogSearch("qwen H200").matches(plan) || !parseCatalogSearch("qwen H20").matches(plan) {
		t.Fatal("GPU search ignored an exclusion or confused H20 with H200")
	}
}

func TestCommunityPlanningGPU(t *testing.T) {
	for _, tc := range []struct {
		name string
		gpus chipmatch.Predicate
		want bool
	}{
		{"ZZZ-missing-chip-123", chipmatch.Predicate{Vendor: "nvidia"}, false},
		{"ZZZ-missing-chip-123", chipmatch.Predicate{Vendor: "nvidia", Name: "ZZZ-missing-chip-123"}, true},
		{"ZZZ-missing-chip-123", chipmatch.Predicate{Vendor: "nvidia", CC: ">=8.0"}, false},
		{"RTX 5090", chipmatch.Predicate{Vendor: "nvidia"}, true},
		{"H20", chipmatch.Predicate{Vendor: "nvidia", CC: ">=9.0"}, true},
		{"H20", chipmatch.Predicate{Vendor: "nvidia", CC: ">=10.0"}, false},
		{"H20", chipmatch.Predicate{Vendor: "amd"}, false},
		{"MI300X", chipmatch.Predicate{Vendor: "amd", ArchID: "gfx942"}, true},
		{"MI300X", chipmatch.Predicate{Vendor: "amd", ArchID: "gfx90a"}, false},
	} {
		device, known := catalogDevice(tc.name)
		p := Plan{SpecName: "generic", GPUs: tc.gpus}
		if got := p.matchesPlanningGPU(tc.name, device, known); got != tc.want {
			t.Errorf("%q %+v: got %v, want %v", tc.name, tc.gpus, got, tc.want)
		}
	}
}

func TestCommunityCatalogExclusions(t *testing.T) {
	plan := Plan{SpecName: "spec", Quantization: "BF16", GPUs: chipmatch.Predicate{Vendor: "nvidia", Name: "H20"}, Unsupported: []ic.UnsupportedGPU{{Quantization: "BF16", GPUs: ic.GPUSelector{Vendor: "nvidia", CC: ">=9.0"}, Reason: "unsupported"}}}
	gpu := chipmatch.GPU{Name: "NVIDIA H20", Vendor: "nvidia", CC: 9}
	if plan.hardwareMatch(gpu) != "mismatch" {
		t.Fatal("native exclusion ignored")
	}
	gpu.CC = 0
	if plan.hardwareMatch(gpu) != "unknown" {
		t.Fatal("missing veto data treated as compatible")
	}
	plan.Quantization = "FP8"
	if plan.hardwareMatch(gpu) != "match" {
		t.Fatal("unrelated quantization vetoed")
	}
	plan.GPUs.CC = ">=8.0"
	if plan.hardwareMatch(gpu) != "unknown" {
		t.Fatal("missing compute capability")
	}
	gpu.CC = 9
	if plan.hardwareMatch(gpu) != "match" {
		t.Fatal("complete hardware should match")
	}
}
