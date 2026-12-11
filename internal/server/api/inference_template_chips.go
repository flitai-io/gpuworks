package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/hardwarecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func specOperationTypes(cache map[string][]string, spec store.InferenceSpecRow) []string {
	raw := strings.TrimSpace(spec.APIContract)
	if raw == "" || raw == "null" {
		return nil
	}
	if cache != nil {
		if cached, ok := cache[raw]; ok {
			return cached
		}
	}
	var explicit inferenceapi.Contract
	if err := json.Unmarshal([]byte(raw), &explicit); err != nil {
		return nil
	}
	contract, err := inferenceapi.NormalizeContract(explicit)
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(contract.Operations))
	ops := make([]string, 0, len(contract.Operations))
	for _, op := range contract.Operations {
		if op.Type == "" {
			continue
		}
		if _, dup := seen[op.Type]; dup {
			continue
		}
		seen[op.Type] = struct{}{}
		ops = append(ops, op.Type)
	}
	if cache != nil {
		cache[raw] = ops
	}
	return ops
}

func specHasOperation(cache map[string][]string, spec store.InferenceSpecRow, target string) bool {
	if target == "" {
		return true
	}
	for _, op := range specOperationTypes(cache, spec) {
		if strings.EqualFold(op, target) {
			return true
		}
	}
	return false
}

func templateChipDTO(row hardwarecatalog.GPU) dto.TemplateChip {
	var aliases []string
	if len(row.Aliases) > 0 {
		aliases = append([]string(nil), row.Aliases...)
	}
	return dto.TemplateChip{
		Key:          row.Key,
		Vendor:       row.Vendor,
		Name:         row.Name,
		DisplayName:  row.DisplayName,
		CC:           row.CC,
		Category:     row.Category,
		Architecture: row.Architecture,
		ArchID:       row.ArchID,
		Aliases:      aliases,
	}
}

func detectedTemplateChipDTO(vendor, name, cc, archID string) dto.DetectedTemplateChip {
	normVendor := accelerator.VendorKey(vendor)
	ccTrim := strings.TrimSpace(cc)
	ccVal := 0.0
	if v, _, ok := hardwarecatalog.ParseCCString(ccTrim); ok {
		ccVal = v
	}
	archTrim := strings.TrimSpace(archID)
	return dto.DetectedTemplateChip{
		Key:          hardwarecatalog.ChipKey(normVendor, name, ccTrim, archTrim),
		Vendor:       normVendor,
		Name:         name,
		DisplayName:  hardwarecatalog.DisplayName(normVendor, name, ccTrim, archTrim),
		CC:           ccTrim,
		ArchID:       archTrim,
		Architecture: hardwarecatalog.ArchitectureLabel(normVendor, ccVal, archTrim),
	}
}

func vendorProfileDTOs() []dto.TemplateChipVendorProfile {
	profiles := hardwarecatalog.VendorProfiles()
	out := make([]dto.TemplateChipVendorProfile, 0, len(profiles))
	for _, p := range profiles {
		presets := make([]dto.TemplateChipArchitecturePreset, 0, len(p.Presets))
		for _, preset := range p.Presets {
			presets = append(presets, dto.TemplateChipArchitecturePreset{
				ID:           preset.ID,
				Architecture: preset.Architecture,
				Value:        preset.Value,
				Examples:     append([]string(nil), preset.Examples...),
			})
		}
		out = append(out, dto.TemplateChipVendorProfile{
			Vendor:           p.Vendor,
			ExtraField:       p.ExtraField,
			ExtraRequired:    p.ExtraRequired,
			AllowManualExtra: p.AllowManualExtra,
			Presets:          presets,
		})
	}
	return out
}

func vendorProfileByID(vendor string) (hardwarecatalog.VendorProfile, bool) {
	for _, p := range hardwarecatalog.VendorProfiles() {
		if p.Vendor == vendor {
			return p, true
		}
	}
	return hardwarecatalog.VendorProfile{}, false
}

func countChipMatches(models []store.InferenceModel, gpu chipmatch.GPU) (dto.TemplateChipMatchPreview, error) {
	var preview dto.TemplateChipMatchPreview
	for _, model := range models {
		matched, err := matchingTemplateSpecs(model, gpu)
		if err != nil {
			return preview, err
		}
		if len(matched) > 0 {
			preview.Models++
			preview.Deployable += int64(len(matched))
		}
	}
	return preview, nil
}

// resolveTemplateChip answers GET /inference-templates/chips/resolve:
// read-only canonicalization, catalog/alias/conflict/duplicate detection,
// validation of required vendor-specific facts (CC / arch_id), and a live
// catalog-wide match count preview using the exact same chipmatch engine.
func (a *apiHandlers) resolveTemplateChip(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rawName := strings.TrimSpace(q.Get("name"))
	rawVendor := strings.TrimSpace(q.Get("vendor"))
	rawCC := strings.TrimSpace(q.Get("cc"))
	rawArchID := strings.TrimSpace(q.Get("arch_id"))

	if rawName == "" && rawVendor == "" && rawCC == "" && rawArchID == "" {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:         "profiles",
			VendorProfiles: vendorProfileDTOs(),
		})
		return
	}
	if rawName == "" {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:      "invalid",
			FieldErrors: map[string]string{"name": messages.ChipFieldErrorNameRequired},
		})
		return
	}
	if len([]rune(rawName)) > 80 {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:      "invalid",
			FieldErrors: map[string]string{"name": messages.ChipFieldErrorNameTooLong},
		})
		return
	}

	if rawVendor == "" {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:          "vendor_required",
			SuggestedVendor: hardwarecatalog.SuggestVendorHint(rawName),
		})
		return
	}

	vendor := accelerator.NormalizeVendor(rawVendor)
	profile, knownVendor := vendorProfileByID(vendor)
	if !knownVendor {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:      "invalid",
			FieldErrors: map[string]string{"vendor": messages.ChipFieldErrorVendorInvalid},
		})
		return
	}

	detectedKeys := map[string]bool{}
	if a.d.Store != nil {
		rows, err := a.d.Store.ListDistinctDetectedGPUs()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, row := range rows {
			detectedKeys[hardwarecatalog.ChipKey(row.Vendor, row.Name, row.CC, row.ArchID)] = true
		}
	}

	loadModels := func() ([]store.InferenceModel, error) {
		if a.d.Store == nil {
			return nil, nil
		}
		return a.d.Store.ListInferenceModels()
	}

	// Catalog & alias resolution catches both same-vendor duplicates and
	// cross-vendor mistakes (e.g. entering M890 while NVIDIA is selected).
	if hit, ok := hardwarecatalog.LookupByNameOrAlias(rawName); ok {
		suggested := templateChipDTO(hit)
		suggestedDetected := detectedKeys[hit.Key]
		if hit.Vendor != vendor {
			writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
				Status:            "vendor_conflict",
				SuggestedChip:     &suggested,
				SuggestedVendor:   hit.Vendor,
				SuggestedDetected: suggestedDetected,
			})
			return
		}
		if suggestedDetected {
			writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
				Status:            "detected_duplicate",
				SuggestedChip:     &suggested,
				SuggestedDetected: true,
			})
			return
		}
		models, err := loadModels()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		preview, err := countChipMatches(models, chipmatch.GPU{
			Name:   accelerator.NormalizeGPUName(hit.Name),
			Vendor: hit.Vendor,
			CC:     hit.CC,
			ArchID: hit.ArchID,
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:        "catalog_match",
			SuggestedChip: &suggested,
			MatchPreview:  &preview,
		})
		return
	}

	// Validate vendor-required extra facts (NVIDIA CC / AMD arch_id).
	fieldErrors := map[string]string{}
	ccVal := 0.0
	ccNorm := ""
	archNorm := ""

	switch profile.ExtraField {
	case "cc":
		if rawCC == "" {
			if profile.ExtraRequired {
				fieldErrors["cc"] = messages.ChipFieldErrorCCRequired
			}
		} else if parsed, formatted, ok := hardwarecatalog.ParseCCString(rawCC); !ok {
			fieldErrors["cc"] = messages.ChipFieldErrorCCInvalid
		} else {
			ccVal = parsed
			ccNorm = formatted
		}
	case "arch_id":
		if rawArchID == "" {
			if profile.ExtraRequired {
				fieldErrors["arch_id"] = messages.ChipFieldErrorArchIDRequired
			}
		} else if !hardwarecatalog.ValidArchID(rawArchID) {
			fieldErrors["arch_id"] = messages.ChipFieldErrorArchIDInvalid
		} else {
			archNorm = strings.ToLower(rawArchID)
		}
	}

	if len(fieldErrors) > 0 {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:      "invalid",
			FieldErrors: fieldErrors,
		})
		return
	}

	chip := detectedTemplateChipDTO(vendor, rawName, ccNorm, archNorm)
	if detectedKeys[chip.Key] {
		writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
			Status:            "detected_duplicate",
			Chip:              &chip,
			SuggestedDetected: true,
		})
		return
	}

	models, err := loadModels()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	preview, err := countChipMatches(models, chipmatch.GPU{
		Name:   accelerator.NormalizeGPUName(rawName),
		Vendor: vendor,
		CC:     ccVal,
		ArchID: archNorm,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.TemplateChipResolution{
		Status:       "custom_valid",
		Chip:         &chip,
		MatchPreview: &preview,
	})
}

type inferenceTemplateFilterParams struct {
	query             string
	engine            string
	operation         string
	source            string
	normalizedGPUName string
	gpu               chipmatch.GPU
}

func parseInferenceTemplateFilterParams(r *http.Request) (inferenceTemplateFilterParams, error) {
	q := r.URL.Query()
	gpuName := strings.TrimSpace(q.Get("gpu"))
	vendor := accelerator.VendorKey(q.Get("vendor"))
	ccRaw := strings.TrimSpace(q.Get("cc"))
	archID := strings.TrimSpace(q.Get("arch_id"))
	cc := 0.0
	if archID != "" && gpuName == "" {
		return inferenceTemplateFilterParams{}, fmt.Errorf("arch_id requires gpu")
	}
	if ccRaw != "" {
		var err error
		cc, err = strconv.ParseFloat(ccRaw, 64)
		if err != nil || math.IsNaN(cc) || math.IsInf(cc, 0) || cc <= 0 || gpuName == "" {
			return inferenceTemplateFilterParams{}, fmt.Errorf("cc must be positive and requires gpu")
		}
	}
	normalizedGPUName := accelerator.NormalizeGPUName(gpuName)
	return inferenceTemplateFilterParams{
		query:             strings.ToLower(strings.TrimSpace(q.Get("q"))),
		engine:            strings.ToLower(strings.TrimSpace(q.Get("engine"))),
		operation:         strings.ToLower(strings.TrimSpace(q.Get("operation"))),
		source:            strings.ToLower(strings.TrimSpace(q.Get("source"))),
		normalizedGPUName: normalizedGPUName,
		gpu:               chipmatch.GPU{Name: normalizedGPUName, Vendor: vendor, CC: cc, ArchID: archID},
	}, nil
}

// summarizeFilteredInferenceModels computes final counts, facet operation
// counts (excluding operation), and available engines (excluding engine) in a
// single pass over allModels with a request-local APIContract parse cache.
func summarizeFilteredInferenceModels(allModels []store.InferenceModel, r *http.Request) (dto.InferenceTemplateSummary, error) {
	params, err := parseInferenceTemplateFilterParams(r)
	if err != nil {
		return dto.InferenceTemplateSummary{}, err
	}
	opCache := map[string][]string{}
	opCounts := map[string]int64{}
	engineSet := map[string]struct{}{}
	var finalModels int64
	var finalSpecs int64

	for _, model := range allModels {
		if !modelMatchesSearchQuery(model, params.query) {
			continue
		}
		baseSpecs := model.Specs
		if params.source != "" {
			baseSpecs = make([]store.InferenceSpecRow, 0, len(model.Specs))
			for _, spec := range model.Specs {
				if spec.Source == params.source {
					baseSpecs = append(baseSpecs, spec)
				}
			}
		}
		if len(baseSpecs) == 0 {
			continue
		}
		if params.normalizedGPUName != "" {
			scoped := model
			scoped.Specs = baseSpecs
			baseSpecs, err = matchingTemplateSpecs(scoped, params.gpu)
			if err != nil {
				return dto.InferenceTemplateSummary{}, err
			}
			if len(baseSpecs) == 0 {
				continue
			}
		}

		modelOps := map[string]bool{}
		var modelFinalSpecs int64
		for _, spec := range baseSpecs {
			engineOK := params.engine == "" || spec.Engine == params.engine
			opOK := specHasOperation(opCache, spec, params.operation)
			if engineOK {
				for _, op := range specOperationTypes(opCache, spec) {
					modelOps[op] = true
				}
			}
			if opOK && spec.Engine != "" {
				engineSet[spec.Engine] = struct{}{}
			}
			if engineOK && opOK {
				modelFinalSpecs++
			}
		}
		for op := range modelOps {
			opCounts[op]++
		}
		if modelFinalSpecs > 0 {
			finalModels++
			finalSpecs += modelFinalSpecs
		}
	}

	availableEngines := make([]string, 0, len(engineSet))
	for eng := range engineSet {
		availableEngines = append(availableEngines, eng)
	}
	sort.Strings(availableEngines)

	return dto.InferenceTemplateSummary{
		Deployable:       finalSpecs,
		Models:           finalModels,
		OperationCounts:  opCounts,
		AvailableEngines: availableEngines,
	}, nil
}

func filterInferenceModels(models []store.InferenceModel, r *http.Request) ([]store.InferenceModel, error) {
	params, err := parseInferenceTemplateFilterParams(r)
	if err != nil {
		return nil, err
	}
	opCache := map[string][]string{}
	var result []store.InferenceModel
	for _, model := range models {
		if !modelMatchesSearchQuery(model, params.query) {
			continue
		}
		copy := model
		copy.Specs = nil
		for _, spec := range model.Specs {
			if params.source != "" && spec.Source != params.source {
				continue
			}
			if params.engine != "" && spec.Engine != params.engine {
				continue
			}
			if params.operation != "" && !specHasOperation(opCache, spec, params.operation) {
				continue
			}
			copy.Specs = append(copy.Specs, spec)
		}
		if params.normalizedGPUName != "" {
			copy.Specs, err = matchingTemplateSpecs(copy, params.gpu)
			if err != nil {
				return nil, err
			}
		}
		if len(copy.Specs) > 0 {
			result = append(result, copy)
		}
	}
	return result, nil
}

func modelMatchesSearchQuery(model store.InferenceModel, query string) bool {
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(model.ModelID+" "+model.DisplayTitle), query) {
		return true
	}
	for _, spec := range model.Specs {
		sources, _ := inferencecatalog.DecodeWeightSources(spec.WeightSources)
		for _, source := range sources {
			if strings.Contains(strings.ToLower(source.RepoID), query) {
				return true
			}
		}
	}
	return false
}
