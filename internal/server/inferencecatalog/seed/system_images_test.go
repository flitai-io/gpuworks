package seed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// systemImageRepository is the repository the embedded image catalog carries:
// the gpuworks-runner matrix (imagecatalog's TestBuiltinSeedIsRunnerMatrix).
// Other gpuworks images a template may run, such as gpuworks/strata, are not
// catalog images: their templates declare the copies themselves
// (TestBuiltinTemplateOtherGpuworksImagesDeclareSources).
const systemImageRepository = "gpuworks/gpuworks-runner:"

// uncataloguedRunnerImages are the runner images the matrix builds and
// publishes but keeps out of the image catalog (catalog: false), such as the
// V100 line: the automatic image pick does not look at the GPU model, so a
// listed V100 image could be picked for other cards.
func uncataloguedRunnerImages(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile("../../../../build/runner-images/matrix.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var matrix struct {
		Items []struct {
			ID       string `yaml:"id"`
			Revision string `yaml:"revision"`
			Catalog  *bool  `yaml:"catalog"`
		} `yaml:"items"`
	}
	if err := yaml.Unmarshal(raw, &matrix); err != nil {
		t.Fatal(err)
	}
	images := map[string]bool{}
	for _, item := range matrix.Items {
		if item.Catalog != nil && !*item.Catalog {
			images[systemImageRepository+item.ID+"-"+item.Revision] = true
		}
	}
	return images
}

// A built-in template that runs a runner image gets its pull sources from the
// image catalog row of that image, not from image_sources of its own (ADR 0038:
// the platform's mirrors belong to system images). That only holds while every
// such image still resolves to a row of the embedded image catalog: bumping the
// runner matrix without moving the templates would leave them with the
// canonical Docker Hub reference as their only source, and nothing else would
// notice. The check goes through the store, the way a deployment resolves it.
func TestBuiltinTemplateSystemImagesResolveToImageCatalogRows(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "system-images.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := imagecatalog.SyncSeed(st); err != nil {
		t.Fatal(err)
	}

	uncatalogued := uncataloguedRunnerImages(t)
	prefixes := []string{systemImageRepository, "docker.io/" + systemImageRepository, "quay.io/" + systemImageRepository, "swr.cn-southwest-2.myhuaweicloud.com/" + systemImageRepository}
	users := map[string][]string{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			for _, prefix := range prefixes {
				if tag, ok := strings.CutPrefix(spec.Image, prefix); ok {
					if uncatalogued[systemImageRepository+tag] {
						if len(spec.ImageSources) == 0 {
							t.Errorf("%s/%s runs uncatalogued %s without image_sources", model.ModelID, spec.Name, spec.Image)
						}
						break
					}
					users[spec.Image] = append(users[spec.Image], model.ModelID+"/"+spec.Name)
					break
				}
			}
		}
	}
	if len(users) == 0 {
		t.Fatal("no built-in template runs a runner image; the check would pass vacuously")
	}
	images := make([]string, 0, len(users))
	for image := range users {
		images = append(images, image)
	}
	sort.Strings(images)
	for _, image := range images {
		row, err := st.ResolveImageRef(image)
		if err != nil {
			t.Errorf("%s (used by %d specs, e.g. %s) is not in the embedded image catalog: %v", image, len(users[image]), users[image][0], err)
			continue
		}
		var sources []string
		if err := json.Unmarshal([]byte(row.RegistrySources), &sources); err != nil {
			t.Errorf("%s: catalog registry_sources do not decode: %v", image, err)
			continue
		}
		registry := 0
		for _, source := range sources {
			if !imagecatalog.IsArchiveURL(source) {
				registry++
			}
		}
		if row.Deprecated || !row.Enabled {
			t.Errorf("%s: template runner unavailable", image)
		}
		if registry == 0 {
			t.Errorf("%s resolves to catalog row %s without registry sources; templates using it could only pull the canonical reference", image, row.ImageRef)
		}
	}
}

// A gpuworks image outside the runner matrix has no image catalog row, so the
// platform offers no mirrors for it; gpuworks publishes its images to quay and
// SWR as well, and a built-in template running one lists those copies in
// image_sources, or a mainland deployment could only try Docker Hub.
func TestBuiltinTemplateOtherGpuworksImagesDeclareSources(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if !strings.HasPrefix(spec.Image, "gpuworks/") || strings.HasPrefix(spec.Image, systemImageRepository) {
				continue
			}
			checked++
			if len(spec.ImageSources) == 0 {
				t.Errorf("%s/%s runs %s without image_sources", model.ModelID, spec.Name, spec.Image)
			}
		}
	}
	if checked == 0 {
		t.Log("no built-in template runs a gpuworks image outside the runner matrix")
	}
}

func TestBuiltinTemplateImagesArePubliclyPullable(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	specRefs := map[string][]string{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			where := model.ModelID + "/" + spec.Name
			specRefs[where] = append([]string{spec.Image}, spec.ImageSources...)
		}
	}
	for _, problem := range publicPullProblems(specRefs) {
		t.Error(problem)
	}
}

func TestPublicPullGateAdmitsOnlyGrandfatheredPrivateImages(t *testing.T) {
	privateImage := "registry.zstack.ai/vendor/plamo:v0.26.0"
	privateMirror := "reg.docker.alibaba-inc.com:443/vendor/plamo:v0.26.0"
	privateMirrorNoPort := "reg.docker.alibaba-inc.com/vendor/plamo:v0.26.0"
	publicRegistryWithPort := "quay.io:443/vendor/plamo:v0.26.0"

	for _, tc := range []struct {
		name      string
		specRefs  map[string][]string
		wantError string
	}{
		{
			name: "newly listed private primary is rejected",
			specRefs: map[string][]string{
				"pfnet/plamo-2-translate/bf16-vllm-nvidia-general": {privateImage},
			},
			wantError: privateImage,
		},
		{
			name: "fifth M890P profile is rejected",
			specRefs: map[string][]string{
				"qwen/qwen3.8-flash-next/fp8-sglang-ppu-m890p-tp8-256k": {m890pASLLMImage},
				"qwen/qwen3.8-flash-next/fp8-sglang-ppu-m890p-tp8-128k": {m890pASLLMImage},
			},
			wantError: "qwen/qwen3.8-flash-next/fp8-sglang-ppu-m890p-tp8-128k references " + m890pASLLMImage,
		},
		{
			name: "private mirror with port is rejected",
			specRefs: map[string][]string{
				"qwen/qwen3.8-flash-next/fp8-sglang-ppu-m890p-tp8-128k": {m890pASLLMImage, privateMirror},
			},
			wantError: privateMirror,
		},
		{
			name: "private mirror without port is rejected",
			specRefs: map[string][]string{
				"qwen/qwen3.8-flash-next/fp8-sglang-ppu-m890p-tp8-128k": {m890pASLLMImage, privateMirrorNoPort},
			},
			wantError: privateMirrorNoPort,
		},
		{
			name: "public registry with port is allowed",
			specRefs: map[string][]string{
				"pfnet/plamo-2-translate/bf16-vllm-nvidia-general": {publicRegistryWithPort},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := publicPullProblems(tc.specRefs)
			if tc.wantError != "" {
				if len(problems) == 0 {
					t.Fatalf("expected private reference %s to be rejected", tc.wantError)
				}
				if !containsProblem(problems, tc.wantError) {
					t.Fatalf("problems %v do not mention %q", problems, tc.wantError)
				}
				return
			}
			if len(problems) != 0 {
				t.Fatalf("public reference rejected: %v", problems)
			}
		})
	}
}

func TestRegistryHostNormalizationIgnoresPortAndTrailingDot(t *testing.T) {
	for _, tc := range []struct {
		image string
		host  string
	}{
		{"registry.zstack.ai:443/vendor/image:v1", "registry.zstack.ai"},
		{"REGISTRY.ZSTACK.AI./vendor/image:v1", "registry.zstack.ai"},
		{"reg.docker.alibaba-inc.com:443/vendor/image:v1", "reg.docker.alibaba-inc.com"},
		{"quay.io:443/vendor/image:v1", "quay.io"},
		{"gpuworks/gpuworks-runner:r1", "docker.io"},
	} {
		if got := catalogImageHost(tc.image); got != tc.host {
			t.Errorf("catalogImageHost(%q) = %q, want %q", tc.image, got, tc.host)
		}
	}
}

func blockedReason(manifest blockedUpstreamImageManifest, image string) string {
	for _, entry := range manifest.Entries {
		if entry.Image == image {
			return entry.Reason
		}
	}
	return "blocked legacy reference"
}
