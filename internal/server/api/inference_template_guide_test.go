package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
)

func TestTemplateGuidesStayWithTheirSpecsInLocalAndOnlineDetails(t *testing.T) {
	const model = "qwen/qwen3.8-27b"
	const ppu = "bf16-vllm-ppu-1d4bf0f2"
	const ascend = "int8-vllm-ascend-950pr-0a447e8a"
	run := newOfficialCatalogRun(t)
	archive, digest, _, err := seed.Published()
	if err != nil {
		t.Fatal(err)
	}
	channel := newTestChannel(t)
	channel.publishTemplateCatalog(archive, digest, inferencecatalog.PackageSchemaVersion)
	run.useChannel(channel)
	for _, selected := range []string{"", ppu, ascend} {
		path := "/api/v1/inference-templates/model/" + model
		if selected != "" {
			q := url.Values{"spec_name": {selected}, "model_id": {model}, "package_digest": {digest}}
			path = "/api/v1/inference-templates/channels/nightly/spec?" + q.Encode()
		}
		resp := run.do(http.MethodGet, path, nil)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s: %d %.220s", path, resp.Code, resp.Body.String())
		}
		var view struct {
			Readme string `json:"readme_zh_cn_content"`
			Specs  []struct {
				Name  string `json:"name"`
				Guide *struct {
					ZH string `json:"zh_cn"`
					EN string `json:"en"`
				} `json:"guide"`
			} `json:"specs"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(view.Readme, ppu) || !strings.Contains(view.Readme, "R9700") || strings.Contains(view.Readme, "<!-- gpuworks:") {
			t.Errorf("incomplete model guide for %q", selected)
		}
		if selected != "" && (len(view.Specs) != 1 || view.Specs[0].Name != selected) {
			t.Fatalf("online detail should only contain %s", selected)
		}
		seen := 0
		for _, spec := range view.Specs {
			if spec.Name != ppu && spec.Name != ascend {
				continue
			}
			seen++
			if spec.Guide == nil {
				t.Errorf("missing guide scope for %s (%q)", spec.Name, selected)
				continue
			}
			for _, doc := range []string{spec.Guide.ZH, spec.Guide.EN} {
				if spec.Name == ascend && doc != "" {
					t.Errorf("950PR inherited a different spec's measurement: %.80s", doc)
				}
				if spec.Name == ppu && (!strings.Contains(doc, ppu) || !strings.Contains(doc, "TPOT") || strings.Contains(doc, "R9700")) {
					t.Errorf("wrong PPU guide: %.80s", doc)
				}
			}
		}
		if selected == "" && seen != 2 {
			t.Fatal("local catalog must include both specs")
		}
	}
}
