package seed

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// groundedOfficialRunnerSpecs are built-in specs that used to name an image
// outside the gpuworks namespace although an official runner tier already
// existed for them. Each entry records the tier the catalog now runs.
//
// The four Qwen4-35B-A3B Hygon BW SGLang specs named the raw SourceFind image
// harbor.sourcefind.cn:5443/company/dcu/sglang:0.5.23-dtk26041-hcu, which is the
// exact base of dtk26.04-sglang0.5.23-r3 (build/runner-images/matrix.yaml). The
// tier keeps that base and adds the Qwen4 compatibility and speculative-decoding
// patches the specs rely on, so the published image is the grounded replacement.
var groundedOfficialRunnerSpecs = map[string]string{
	"qwen/qwen4-35b-a3b/bf16-sglang-hygon-bw-tp2":     "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
	"qwen/qwen4-35b-a3b/fp8-sglang-hygon-bw-tp2-128k": "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
	"qwen/qwen4-35b-a3b/w8a8-sglang-hygon-bw-tp2":     "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
	"qwen/qwen4-35b-a3b/w8a8-sglang-hygon-bw-tp2-mtp": "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
}

// grandfatheredPrivateImageSpecs are the four PPU M890P profiles whose
// existing private Alibaba reference predates ADR 0130. The grandfather is
// deliberately identity-exact: a newly added spec, or the same spec moved to a
// different image, cannot inherit it merely by appearing in the blocked list.
var grandfatheredM890PImageSpecs = map[string]string{
	"deepseek-ai/deepseek-v4-flash-0731/" + m890pSpecName: m890pASLLMImage,
	"deepseek-ai/deepseek-v4-pro-0813/" + m890pSpecName:   m890pASLLMImage,
	"deepseek-ai/deepseek-v4.1-flash/" + m890pSpecName:    m890pASLLMImage,
	"qwen/qwen3.8-flash-next/" + m890pSpecName:            m890pASLLMImage,
}

const (
	upstreamImagesManifest        = "upstream_images.yaml"
	upstreamImagesBlockedManifest = "upstream_images_blocked.yaml"
)

// upstreamImageException is one reviewed ADR 0130 exception. The exact spec
// list is the identity contract: a different profile cannot inherit an image
// merely because the total number of outside specs stays unchanged.
type upstreamImageException struct {
	Image       string   `yaml:"image"`
	Publisher   string   `yaml:"publisher"`
	Models      []string `yaml:"models"`
	Specs       []string `yaml:"specs"`
	Platforms   []string `yaml:"platforms"`
	MigrateWhen string   `yaml:"migrate_when"`
	Note        string   `yaml:"note"`
}

type blockedUpstreamImage struct {
	Image  string   `yaml:"image"`
	Models []string `yaml:"models"`
	Specs  []string `yaml:"specs"`
	Reason string   `yaml:"reason"`
}

type upstreamImageManifest struct {
	Entries []upstreamImageException `yaml:"entries"`
}

type blockedUpstreamImageManifest struct {
	Entries []blockedUpstreamImage `yaml:"entries"`
}

var immutableImageDigest = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

func loadUpstreamImageManifest(t *testing.T) upstreamImageManifest {
	t.Helper()
	raw, err := os.ReadFile(upstreamImagesManifest)
	if err != nil {
		t.Fatal(err)
	}
	var manifest upstreamImageManifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse %s: %v", upstreamImagesManifest, err)
	}
	if len(manifest.Entries) == 0 {
		t.Fatalf("%s has no entries", upstreamImagesManifest)
	}
	if problems := upstreamMigrationConditionProblems(manifest, releaseTagGrammar(t)); len(problems) != 0 {
		t.Fatalf("%s has invalid migration conditions: %s", upstreamImagesManifest, strings.Join(problems, "; "))
	}
	return manifest
}

func loadBlockedUpstreamImageManifest(t *testing.T) blockedUpstreamImageManifest {
	t.Helper()
	raw, err := os.ReadFile(upstreamImagesBlockedManifest)
	if err != nil {
		t.Fatal(err)
	}
	var manifest blockedUpstreamImageManifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse %s: %v", upstreamImagesBlockedManifest, err)
	}
	if len(manifest.Entries) == 0 {
		t.Fatalf("%s has no entries", upstreamImagesBlockedManifest)
	}
	return manifest
}

// catalogImageRepository is the repository path with any registry host removed.
func catalogImageRepository(image string) string {
	if first, rest, ok := strings.Cut(image, "/"); ok {
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			return rest
		}
	}
	return image
}

func inGpuworksNamespace(image string) bool {
	repository := catalogImageRepository(image)
	first, _, _ := strings.Cut(repository, "/")
	return first == "gpuworks"
}

func catalogImageHost(image string) string {
	first, _, ok := strings.Cut(image, "/")
	if !ok {
		return "docker.io"
	}
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return normalizeRegistryHost(first)
	}
	return "docker.io"
}

// normalizeRegistryHost compares hosts independently of a trailing port and a
// trailing DNS root dot. A Docker Hub reference without a registry component
// is still docker.io; a reference with an explicit port keeps the same host
// identity as the portless spelling.
func normalizeRegistryHost(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return ""
	}
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	return strings.TrimSuffix(host, ".")
}

func isPrivateRegistryHost(host string) bool {
	host = normalizeRegistryHost(host)
	return host == "registry.zstack.ai" || host == "alibaba-inc.com" || strings.HasSuffix(host, ".alibaba-inc.com")
}

func isCommunityImage(image string) bool {
	repository := strings.ToLower(catalogImageRepository(image))
	return repository == "eugr" || strings.HasPrefix(repository, "eugr/")
}

func checkUpstreamImageException(entry upstreamImageException) []string {
	var problems []string
	switch entry.Publisher {
	case "engine", "vendor", "model":
	default:
		problems = append(problems, fmt.Sprintf("publisher %q is not one of engine, vendor, model", entry.Publisher))
	}
	if !immutableImageDigest.MatchString(entry.Image) {
		problems = append(problems, "image is not pinned to @sha256:<64 hex>")
	}
	if host := catalogImageHost(entry.Image); isPrivateRegistryHost(host) {
		problems = append(problems, fmt.Sprintf("image uses private registry host %q", host))
	}
	if isCommunityImage(entry.Image) {
		problems = append(problems, "community image is not an eligible ADR 0130 exception")
	}
	if len(entry.Models) == 0 || len(entry.Specs) == 0 {
		problems = append(problems, "models and specs must both be non-empty")
	}
	if len(entry.Platforms) == 0 {
		problems = append(problems, "platforms must be non-empty")
	}
	if strings.TrimSpace(entry.MigrateWhen) == "" {
		problems = append(problems, "migrate_when is required")
	}
	if strings.TrimSpace(entry.Note) == "" {
		problems = append(problems, "note is required")
	}
	return problems
}

func grandfatheredPrivateImage(spec, image string) bool {
	grandfathered, ok := grandfatheredM890PImageSpecs[spec]
	return ok && image == grandfathered
}

// publicPullProblems reports every built-in reference that an ordinary user
// cannot pull publicly. Private registry prohibition is unconditional; the
// only grandfathered references are the exact four legacy M890P profiles and
// their original image. The editable blocked manifest is intentionally not an
// input: adding an entry there must never authorize a private template image.
func publicPullProblems(specRefs map[string][]string) []string {
	var problems []string
	for spec, refs := range specRefs {
		for _, ref := range refs {
			host := catalogImageHost(ref)
			if !isPrivateRegistryHost(host) {
				continue
			}
			if grandfatheredPrivateImage(spec, ref) {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s references %s on private registry %s; list a public copy instead", spec, ref, host))
		}
	}
	sort.Strings(problems)
	return problems
}

func checkBlockedUpstreamImage(entry blockedUpstreamImage) []string {
	var problems []string
	if strings.TrimSpace(entry.Image) == "" {
		problems = append(problems, "image is required")
	}
	if len(entry.Models) == 0 || len(entry.Specs) == 0 {
		problems = append(problems, "models and specs must both be non-empty")
	}
	if strings.TrimSpace(entry.Reason) == "" {
		problems = append(problems, "reason is required")
	}
	return problems
}

// catalogSpecImages returns each built-in model/spec identity and its image.
func catalogSpecImages(t *testing.T) map[string]string {
	t.Helper()
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			got[model.ModelID+"/"+spec.Name] = spec.Image
		}
	}
	return got
}

// reconcileExceptionCatalog checks exact model/spec identity for both the
// approved and blocked manifests. It is deliberately independent of counts:
// swapping the image of two profiles with equal totals must still fail and
// name both affected profiles.
func reconcileExceptionCatalog(
	specImages map[string]string,
	approved upstreamImageManifest,
	blocked blockedUpstreamImageManifest,
) []string {
	var problems []string
	expected := map[string]string{}
	for _, entry := range approved.Entries {
		for _, spec := range entry.Specs {
			expected[spec] = entry.Image
		}
	}
	for _, entry := range blocked.Entries {
		for _, spec := range entry.Specs {
			if _, exists := expected[spec]; exists {
				problems = append(problems, fmt.Sprintf("%s is listed in both approved and blocked manifests", spec))
				continue
			}
			expected[spec] = entry.Image
		}
	}

	// Detect every spec whose current image differs from its manifest identity,
	// including an official runner spec that was swapped for an exception image.
	for spec, image := range specImages {
		if !inGpuworksNamespace(image) {
			continue
		}
		if want, listed := expected[spec]; listed && want != image {
			problems = append(problems, fmt.Sprintf("%s runs %q, but its reviewed exception identity is %q", spec, image, want))
		}
	}
	for spec, image := range specImages {
		if inGpuworksNamespace(image) {
			continue
		}
		want, listed := expected[spec]
		if !listed {
			problems = append(problems, fmt.Sprintf("%s runs unreviewed outside-gpuworks image %q", spec, image))
			continue
		}
		if want != image {
			problems = append(problems, fmt.Sprintf("%s runs %q, but its reviewed exception identity is %q", spec, image, want))
		}
	}
	for spec, want := range expected {
		image, exists := specImages[spec]
		if !exists {
			problems = append(problems, fmt.Sprintf("%s is listed in an upstream image manifest but no longer exists (reviewed image %q)", spec, want))
			continue
		}
		if image != want {
			problems = append(problems, fmt.Sprintf("%s runs %q, want reviewed image %q", spec, image, want))
		}
	}
	sort.Strings(problems)
	return problems
}

func TestBuiltinCatalogGroundedSpecsUseOfficialRunnerImages(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			where := model.ModelID + "/" + spec.Name
			want, ok := groundedOfficialRunnerSpecs[where]
			if !ok {
				continue
			}
			seen[where] = true
			if spec.Image != want {
				t.Errorf("%s runs %q, want the official runner %q", where, spec.Image, want)
			}
			if !inGpuworksNamespace(spec.Image) {
				t.Errorf("%s runs %q, which is outside the gpuworks namespace", where, spec.Image)
			}
		}
	}
	for where := range groundedOfficialRunnerSpecs {
		if !seen[where] {
			t.Errorf("%s no longer exists; update groundedOfficialRunnerSpecs", where)
		}
	}
}

func TestBuiltinCatalogNonRunnerImagesMatchReviewedIdentities(t *testing.T) {
	specImages := catalogSpecImages(t)
	approved := loadUpstreamImageManifest(t)
	blocked := loadBlockedUpstreamImageManifest(t)
	for _, problem := range reconcileExceptionCatalog(specImages, approved, blocked) {
		t.Error(problem)
	}
	approvedSpecs, blockedSpecs := 0, 0
	for _, entry := range approved.Entries {
		approvedSpecs += len(entry.Specs)
	}
	for _, entry := range blocked.Entries {
		blockedSpecs += len(entry.Specs)
	}
	t.Logf("outside-gpuworks inventory: %d verified exceptions across %d specs, %d unresolved legacy blocked references across %d specs",
		len(approved.Entries), approvedSpecs, len(blocked.Entries), blockedSpecs)
}

func TestUpstreamExceptionManifestMeetsADR0130(t *testing.T) {
	manifest := loadUpstreamImageManifest(t)
	blocked := loadBlockedUpstreamImageManifest(t)
	approvedImages := map[string]bool{}
	approvedSpecs := map[string]string{}
	for _, entry := range manifest.Entries {
		for _, problem := range checkUpstreamImageException(entry) {
			t.Errorf("%s: %s", entry.Image, problem)
		}
		if approvedImages[entry.Image] {
			t.Errorf("%s appears more than once in %s", entry.Image, upstreamImagesManifest)
		}
		approvedImages[entry.Image] = true

		derivedModels := map[string]bool{}
		derivedSpecs := map[string]bool{}
		for _, spec := range entry.Specs {
			if derivedSpecs[spec] {
				t.Errorf("%s: spec %s listed more than once", entry.Image, spec)
			}
			if previous, exists := approvedSpecs[spec]; exists {
				t.Errorf("%s lists spec %s already listed under %s", entry.Image, spec, previous)
			}
			derivedSpecs[spec] = true
			approvedSpecs[spec] = entry.Image
			if !strings.Contains(spec, "/") {
				t.Errorf("%s: spec %q is not model/spec", entry.Image, spec)
				continue
			}
			modelID := spec[:strings.LastIndex(spec, "/")]
			derivedModels[modelID] = true
		}
		if want, got := len(derivedModels), len(entry.Models); want != got {
			t.Errorf("%s: models list has %d entries, derived %d from specs", entry.Image, got, want)
		}
		for model := range derivedModels {
			found := false
			for _, listed := range entry.Models {
				if listed == model {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: models list omits model %q derived from specs", entry.Image, model)
			}
		}
		for _, model := range entry.Models {
			if !derivedModels[model] {
				t.Errorf("%s: models list includes %q that is not derived from specs", entry.Image, model)
			}
		}
	}

	// Approved and blocked lists must not overlap by image or by spec.
	blockedImages := map[string]bool{}
	blockedSpecs := map[string]string{}
	for _, entry := range blocked.Entries {
		for _, problem := range checkBlockedUpstreamImage(entry) {
			t.Errorf("%s: %s", entry.Image, problem)
		}
		if blockedImages[entry.Image] {
			t.Errorf("%s appears more than once in %s", entry.Image, upstreamImagesBlockedManifest)
		}
		blockedImages[entry.Image] = true
		if approvedImages[entry.Image] {
			t.Errorf("%s is both an approved exception and a blocked legacy reference", entry.Image)
		}
		derivedModels := map[string]bool{}
		derivedSpecs := map[string]bool{}
		for _, spec := range entry.Specs {
			if derivedSpecs[spec] {
				t.Errorf("%s: spec %s listed more than once in %s", entry.Image, spec, upstreamImagesBlockedManifest)
			}
			if previous, exists := approvedSpecs[spec]; exists {
				t.Errorf("%s lists spec %s already approved under %s", entry.Image, spec, previous)
			}
			if previous, exists := blockedSpecs[spec]; exists {
				t.Errorf("%s lists spec %s already blocked under %s", entry.Image, spec, previous)
			}
			derivedSpecs[spec] = true
			blockedSpecs[spec] = entry.Image
			if !strings.Contains(spec, "/") {
				t.Errorf("%s: spec %q is not model/spec", entry.Image, spec)
				continue
			}
			modelID := spec[:strings.LastIndex(spec, "/")]
			derivedModels[modelID] = true
			if _, exists := approvedSpecs[spec]; exists {
				t.Errorf("%s lists spec %s already listed in %s", entry.Image, spec, upstreamImagesManifest)
			}
		}
		if len(derivedModels) != len(entry.Models) {
			t.Errorf("%s: models list has %d entries, derived %d from specs", entry.Image, len(entry.Models), len(derivedModels))
		}
		for model := range derivedModels {
			found := false
			for _, listed := range entry.Models {
				if listed == model {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s: models list omits model %q derived from specs", entry.Image, model)
			}
		}
		for _, model := range entry.Models {
			if !derivedModels[model] {
				t.Errorf("%s: models list includes %q that is not derived from specs", entry.Image, model)
			}
		}
	}
	t.Logf("approved exception entries=%d, blocked legacy entries=%d", len(manifest.Entries), len(blocked.Entries))
}

func TestUpstreamExceptionValidationRejectsIneligibleImages(t *testing.T) {
	valid := upstreamImageException{
		Image:       "quay.io/ascend/vllm-ascend@sha256:bd18973e7c9131dc6ce75437fb41178314becddecdcb71f313190c12d325ddd1",
		Publisher:   "vendor",
		Models:      []string{"qwen/qwen4-35b-a3b"},
		Specs:       []string{"qwen/qwen4-35b-a3b/w4a8-vllm-ascend-910b-tp2"},
		Platforms:   []string{"linux/amd64", "linux/arm64"},
		MigrateWhen: "cann9.2-910b-vllm0.32.0",
		Note:        "public pinned vendor build",
	}
	if problems := checkUpstreamImageException(valid); len(problems) != 0 {
		t.Fatalf("public pinned vendor build rejected: %v", problems)
	}

	private := valid
	private.Image = "reg.docker.alibaba-inc.com/ai_container/asllm@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if problems := checkUpstreamImageException(private); !containsProblem(problems, "private registry") {
		t.Errorf("private host accepted: %v", problems)
	}

	mutable := valid
	mutable.Image = "quay.io/ascend/vllm-ascend:qwen4-35b-a3b-a3"
	if problems := checkUpstreamImageException(mutable); !containsProblem(problems, "not pinned") {
		t.Errorf("mutable tag accepted: %v", problems)
	}
	mutableTaggedDigest := valid
	mutableTaggedDigest.Image = "quay.io/ascend/vllm-ascend:qwen4-35b-a3b-a3@sha256:bd18973e7c9131dc6ce75437fb41178314becddecdcb71f313190c12d325ddd1"
	if problems := checkUpstreamImageException(mutableTaggedDigest); len(problems) != 0 {
		t.Errorf("tag+digest vendor build rejected: %v", problems)
	}

	community := valid
	community.Image = "eugr/spark-vllm@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if problems := checkUpstreamImageException(community); !containsProblem(problems, "community") {
		t.Errorf("unreviewed community image accepted: %v", problems)
	}

	invalidPublisher := valid
	invalidPublisher.Publisher = "community"
	if problems := checkUpstreamImageException(invalidPublisher); !containsProblem(problems, "publisher") {
		t.Errorf("invalid publisher accepted: %v", problems)
	}
}

func containsProblem(problems []string, needle string) bool {
	for _, problem := range problems {
		if strings.Contains(problem, needle) {
			return true
		}
	}
	return false
}

func TestCatalogImageNamespaceReadsAnyRegistry(t *testing.T) {
	for _, tc := range []struct {
		image string
		want  bool
	}{
		{"gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3", true},
		{"quay.io/gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4", true},
		{"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-sglang0.5.23-r1", true},
		{"gpuworks/strata:0.1-gw6", true},
		{"vllm/vllm-openai:v0.26.0", false},
		{"harbor.sourcefind.cn:5443/company/dcu/sglang:0.5.23-dtk26041-hcu", false},
		{"notgpuworks/gpuworks-runner:r1", false},
	} {
		if got := inGpuworksNamespace(tc.image); got != tc.want {
			t.Errorf("inGpuworksNamespace(%q) = %v, want %v", tc.image, got, tc.want)
		}
	}
}

// TestExceptionIdentityRejectsEqualCountImageSwap reproduces the P2-3 failure:
// swapping two NVIDIA general profiles keeps the total outside-spec count and
// image histogram unchanged, but must still fail and name both profiles.
func TestExceptionIdentityRejectsEqualCountImageSwap(t *testing.T) {
	specImages := catalogSpecImages(t)
	approved := loadUpstreamImageManifest(t)
	blocked := loadBlockedUpstreamImageManifest(t)
	first := "pfnet/plamo-2-translate/bf16-vllm-nvidia-general"
	second := "qwen/qwen3-0.6b/bf16-vllm-nvidia-general"
	firstImage, ok := specImages[first]
	if !ok {
		t.Fatalf("missing %s", first)
	}
	secondImage, ok := specImages[second]
	if !ok {
		t.Fatalf("missing %s", second)
	}
	specImages[first], specImages[second] = secondImage, firstImage

	problems := reconcileExceptionCatalog(specImages, approved, blocked)
	foundFirst, foundSecond := false, false
	for _, problem := range problems {
		foundFirst = foundFirst || strings.Contains(problem, first)
		foundSecond = foundSecond || strings.Contains(problem, second)
	}
	if !foundFirst || !foundSecond {
		t.Fatalf("equal-count image swap was not rejected for both profiles: %v", problems)
	}
	if len(problems) < 2 {
		t.Fatalf("swap should name both affected profiles, got: %v", problems)
	}
}
