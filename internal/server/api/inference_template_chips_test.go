package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/hardwarecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func chipResolveTestHandlers(t *testing.T) *apiHandlers {
	t.Helper()
	st, err := store.Open(memdb.DSN(t, "chip_resolve"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	chatModel := flatAPIFixture("acme/chat-llm", "nvidia-hopper")
	chatModel.Specs = []store.InferenceSpecRow{
		{
			Name: "nvidia-hopper", Engine: "vllm", Image: "vllm/vllm-openai:latest", Quantization: "fp8",
			WeightSources: `[{"provider":"huggingface","repo_id":"acme/chat-llm"}]`,
			GPUs:          `{"vendor":"nvidia","cc":">=9.0"}`,
			APIContract:   `{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream"}]}`,
			Args:          `[]`, Env: `{}`, PreStartArgv: `[]`,
		},
		{
			Name: "nvidia-sglang", Engine: "sglang", Image: "lmsysorg/sglang:latest", Quantization: "bf16",
			WeightSources: `[{"provider":"huggingface","repo_id":"acme/chat-llm"}]`,
			GPUs:          `{"vendor":"nvidia","cc":">=8.0"}`,
			APIContract:   `{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream"}]}`,
			Args:          `[]`, Env: `{}`, PreStartArgv: `[]`,
		},
		{
			Name: "hygon-k100", Engine: "vllm", Image: "hygon/vllm:latest", Quantization: "bf16",
			WeightSources: `[{"provider":"modelscope","repo_id":"acme/chat-llm"}]`,
			GPUs:          `{"vendor":"hygon","name":"^K100([ _-]?AI)?$"}`,
			APIContract:   `{"operations":[{"type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream"}]}`,
			Args:          `[]`, Env: `{}`, PreStartArgv: `[]`,
		},
	}

	embedModel := flatAPIFixture("acme/embed-m3", "nvidia-embed")
	embedModel.Specs = []store.InferenceSpecRow{
		{
			Name: "nvidia-embed", Engine: "vllm", Image: "vllm/vllm-openai:latest", Quantization: "fp16",
			WeightSources: `[{"provider":"huggingface","repo_id":"acme/embed-m3"}]`,
			GPUs:          `{"vendor":"nvidia","cc":">=8.0"}`,
			APIContract:   `{"operations":[{"type":"openai.embeddings","endpoint":"/v1/embeddings","mode":"sync"}]}`,
			Args:          `[]`, Env: `{}`, PreStartArgv: `[]`,
		},
	}

	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{chatModel, embedModel}); err != nil {
		t.Fatal(err)
	}

	node, err := st.RegisterNode("node-h100", store.HashToken("token"), "h100-host")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&store.GPU{
		NodeID: node.ID, Index: 0, UUID: "gpu-h100", Name: "NVIDIA H100", Vendor: "nvidia",
		ComputeCapability: "9.0", MemoryTotal: 80 << 30,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return &apiHandlers{d: Deps{Store: st}}
}

func TestResolveTemplateChipCoversAllStatusesAndMatchesSummary(t *testing.T) {
	h := chipResolveTestHandlers(t)

	resolve := func(params url.Values) dto.TemplateChipResolution {
		t.Helper()
		rec := httptest.NewRecorder()
		h.resolveTemplateChip(rec, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/chips/resolve?"+params.Encode(), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("resolve %s status=%d body=%s", params.Encode(), rec.Code, rec.Body.String())
		}
		var out dto.TemplateChipResolution
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode resolve: %v", err)
		}
		return out
	}

	// 1. Unknown chip without vendor must NOT guess NVIDIA.
	unknown := resolve(url.Values{"name": {"FutureX-999"}})
	if unknown.Status != "vendor_required" || unknown.SuggestedVendor != "" {
		t.Fatalf("unknown without vendor = %+v, want vendor_required with empty suggested_vendor", unknown)
	}

	// 2. NVIDIA-like variant without vendor suggests NVIDIA.
	hint := resolve(url.Values{"name": {"H800D"}})
	if hint.Status != "vendor_required" || hint.SuggestedVendor != accelerator.VendorNVIDIA {
		t.Fatalf("H800D without vendor = %+v, want suggested_vendor=nvidia", hint)
	}

	// 3. Cross-vendor conflict: M890 under NVIDIA -> PPU M890.
	conflict := resolve(url.Values{"vendor": {"nvidia"}, "name": {"M890"}})
	if conflict.Status != "vendor_conflict" || conflict.SuggestedChip == nil || conflict.SuggestedChip.Name != "PPU M890" || conflict.SuggestedDetected {
		t.Fatalf("M890 under nvidia = %+v, want vendor_conflict -> PPU M890", conflict)
	}

	// 4. Detected duplicate: H100 under NVIDIA -> detected_duplicate.
	dup := resolve(url.Values{"vendor": {"nvidia"}, "name": {"H100"}})
	if dup.Status != "detected_duplicate" || !dup.SuggestedDetected {
		t.Fatalf("H100 duplicate = %+v, want detected_duplicate", dup)
	}

	// 5. Catalog match via alias: H20 under NVIDIA -> catalog_match with preview.
	catHit := resolve(url.Values{"vendor": {"nvidia"}, "name": {"H20"}})
	if catHit.Status != "catalog_match" || catHit.SuggestedChip == nil || catHit.SuggestedChip.Name != "NVIDIA H20" || catHit.MatchPreview == nil || catHit.MatchPreview.Models != 2 {
		t.Fatalf("H20 catalog match = %+v", catHit)
	}

	// 6. Custom NVIDIA without CC is rejected (CC required).
	missingCC := resolve(url.Values{"vendor": {"nvidia"}, "name": {"H800D"}})
	if missingCC.Status != "invalid" || missingCC.FieldErrors["cc"] != messages.ChipFieldErrorCCRequired {
		t.Fatalf("H800D without CC = %+v, want %s", missingCC, messages.ChipFieldErrorCCRequired)
	}

	// 6b. Server-owned format/range/length checks return ADR 0067 field-error constants.
	badCC := resolve(url.Values{"vendor": {"nvidia"}, "name": {"H800D"}, "cc": {"99"}})
	if badCC.Status != "invalid" || badCC.FieldErrors["cc"] != messages.ChipFieldErrorCCInvalid {
		t.Fatalf("H800D with cc=99 = %+v, want %s", badCC, messages.ChipFieldErrorCCInvalid)
	}
	badArch := resolve(url.Values{"vendor": {"amd"}, "name": {"MI308X"}, "arch_id": {"bad arch!"}})
	if badArch.Status != "invalid" || badArch.FieldErrors["arch_id"] != messages.ChipFieldErrorArchIDInvalid {
		t.Fatalf("MI308X with invalid arch_id = %+v, want %s", badArch, messages.ChipFieldErrorArchIDInvalid)
	}
	badVendor := resolve(url.Values{"vendor": {"bogus"}, "name": {"X1"}})
	if badVendor.Status != "invalid" || badVendor.FieldErrors["vendor"] != messages.ChipFieldErrorVendorInvalid {
		t.Fatalf("bogus vendor = %+v, want %s", badVendor, messages.ChipFieldErrorVendorInvalid)
	}

	// 7. Custom AMD without arch_id is rejected (arch_id required).
	missingArch := resolve(url.Values{"vendor": {"amd"}, "name": {"MI308X"}})
	if missingArch.Status != "invalid" || missingArch.FieldErrors["arch_id"] != messages.ChipFieldErrorArchIDRequired {
		t.Fatalf("MI308X without arch_id = %+v, want %s", missingArch, messages.ChipFieldErrorArchIDRequired)
	}

	// 8. Custom NVIDIA with valid CC returns custom_valid and equals /summary.
	valid := resolve(url.Values{"vendor": {"nvidia"}, "name": {"H800D"}, "cc": {"9.0"}})
	if valid.Status != "custom_valid" || valid.Chip == nil || valid.MatchPreview == nil {
		t.Fatalf("H800D with CC 9.0 = %+v", valid)
	}
	if valid.Chip.CC != "9" || valid.Chip.Key != hardwarecatalog.ChipKey("nvidia", "H800D", "9", "") {
		t.Fatalf("unexpected resolved chip identity: %+v", valid.Chip)
	}
	sumRec := httptest.NewRecorder()
	h.summarizeInferenceTemplates(sumRec, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/summary?vendor=nvidia&gpu=H800D&cc=9", nil))
	if sumRec.Code != http.StatusOK {
		t.Fatalf("summary status=%d body=%s", sumRec.Code, sumRec.Body.String())
	}
	var sum dto.InferenceTemplateSummary
	if err := json.Unmarshal(sumRec.Body.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.Models != valid.MatchPreview.Models || sum.Deployable != valid.MatchPreview.Deployable {
		t.Fatalf("resolve preview %+v != summary %+v", valid.MatchPreview, sum)
	}
}

func TestSummaryPreservesOperationCountsAndAvailableEnginesAndNormalizesHygonName(t *testing.T) {
	h := chipResolveTestHandlers(t)

	// Filtering by operation=openai.chat & engine=vllm must keep openai.embeddings count > 0
	// and keep sglang in available_engines so other filter pills never disappear or zero out.
	rec := httptest.NewRecorder()
	h.summarizeInferenceTemplates(rec, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/summary?vendor=nvidia&gpu=NVIDIA+H20&cc=9&operation=openai.chat&engine=vllm", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("summary status=%d body=%s", rec.Code, rec.Body.String())
	}
	var sum dto.InferenceTemplateSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.Models != 1 || sum.Deployable != 1 {
		t.Fatalf("filtered counts = %+v, want 1 model / 1 spec", sum)
	}
	if sum.OperationCounts["openai.chat"] != 1 || sum.OperationCounts["openai.embeddings"] != 1 {
		t.Fatalf("operation_counts = %+v, want both chat=1 and embeddings=1", sum.OperationCounts)
	}
	if len(sum.AvailableEngines) != 2 || sum.AvailableEngines[0] != "sglang" || sum.AvailableEngines[1] != "vllm" {
		t.Fatalf("available_engines = %+v, want [sglang vllm]", sum.AvailableEngines)
	}

	// Passing "Hygon K100" must normalize to "K100" and match ^K100([ _-]?AI)?$.
	hygonRec := httptest.NewRecorder()
	h.summarizeInferenceTemplates(hygonRec, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/summary?vendor=hygon&gpu=Hygon+K100", nil))
	if hygonRec.Code != http.StatusOK {
		t.Fatalf("hygon summary status=%d body=%s", hygonRec.Code, hygonRec.Body.String())
	}
	var hygonSum dto.InferenceTemplateSummary
	if err := json.Unmarshal(hygonRec.Body.Bytes(), &hygonSum); err != nil {
		t.Fatalf("decode hygon summary: %v", err)
	}
	if hygonSum.Models != 1 || hygonSum.Deployable != 1 {
		t.Fatalf("Hygon K100 normalized summary = %+v, want 1 model / 1 spec", hygonSum)
	}
}

func TestListTemplateChipsReturnsCanonicalKeysAndResolveServesVendorProfiles(t *testing.T) {
	rec := httptest.NewRecorder()
	(&apiHandlers{}).listTemplateChips(rec, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/chips", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var items []dto.TemplateChip
	if err := unmarshalList(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("decode chips list: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("expected non-empty chips list")
	}
	for _, item := range items {
		if item.Key == "" || item.DisplayName == "" {
			t.Fatalf("catalog chip missing key/display_name: %+v", item)
		}
	}

	profRec := httptest.NewRecorder()
	(&apiHandlers{}).resolveTemplateChip(profRec, httptest.NewRequest(http.MethodGet, "/api/v1/inference-templates/chips/resolve", nil))
	if profRec.Code != http.StatusOK {
		t.Fatalf("profiles status=%d body=%s", profRec.Code, profRec.Body.String())
	}
	var profOut dto.TemplateChipResolution
	if err := json.Unmarshal(profRec.Body.Bytes(), &profOut); err != nil {
		t.Fatalf("decode profiles: %v", err)
	}
	if profOut.Status != "profiles" || len(profOut.VendorProfiles) == 0 {
		t.Fatalf("unexpected profiles response: %+v", profOut)
	}
}

func TestResolveTemplateChipRouteContractAndLiteralWireJSON(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })

	// 1. Unauthenticated request is rejected with 401.
	if rec := rig.do("", http.MethodGet, "/api/v1/inference-templates/chips/resolve", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status=%d body=%s, want 401", rec.Code, rec.Body.String())
	}

	// 2. Wrong HTTP method is rejected with 405.
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/inference-templates/chips/resolve", `{}`); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status=%d body=%s, want 405", rec.Code, rec.Body.String())
	}

	// 3. Literal wire JSON + round-trip check for invalid field_errors.
	invRec := rig.do(rig.session, http.MethodGet, "/api/v1/inference-templates/chips/resolve?vendor=nvidia&name=H800D&cc=99", "")
	if invRec.Code != http.StatusOK {
		t.Fatalf("invalid cc status=%d body=%s", invRec.Code, invRec.Body.String())
	}
	wantInvalid := `{"status":"invalid","field_errors":{"cc":"CC_INVALID"}}`
	if got := strings.TrimSpace(invRec.Body.String()); got != wantInvalid {
		t.Fatalf("invalid wire JSON = %s, want %s", got, wantInvalid)
	}
	var roundTrip dto.TemplateChipResolution
	if err := json.Unmarshal([]byte(wantInvalid), &roundTrip); err != nil {
		t.Fatalf("unmarshal invalid wire JSON: %v", err)
	}
	reencoded, err := json.Marshal(roundTrip)
	if err != nil || string(reencoded) != wantInvalid {
		t.Fatalf("round-trip invalid JSON = %s (%v), want %s", string(reencoded), err, wantInvalid)
	}

	// 4. Literal wire JSON + round-trip check for custom_valid with match_preview.
	okRec := rig.do(rig.session, http.MethodGet, "/api/v1/inference-templates/chips/resolve?vendor=nvidia&name=H800D&cc=9.0", "")
	if okRec.Code != http.StatusOK {
		t.Fatalf("custom_valid status=%d body=%s", okRec.Code, okRec.Body.String())
	}
	wantValid := `{"status":"custom_valid","chip":{"key":"` + hardwarecatalog.ChipKey("nvidia", "H800D", "9", "") + `","vendor":"nvidia","name":"H800D","display_name":"H800D","cc":"9","architecture":"Hopper"},"match_preview":{"models":0,"deployable":0}}`
	if got := strings.TrimSpace(okRec.Body.String()); got != wantValid {
		t.Fatalf("custom_valid wire JSON = %s, want %s", got, wantValid)
	}
	var validRoundTrip dto.TemplateChipResolution
	if err := json.Unmarshal([]byte(wantValid), &validRoundTrip); err != nil {
		t.Fatalf("unmarshal custom_valid wire JSON: %v", err)
	}
	reencodedValid, err := json.Marshal(validRoundTrip)
	if err != nil || string(reencodedValid) != wantValid {
		t.Fatalf("round-trip custom_valid JSON = %s (%v), want %s", string(reencodedValid), err, wantValid)
	}
}
