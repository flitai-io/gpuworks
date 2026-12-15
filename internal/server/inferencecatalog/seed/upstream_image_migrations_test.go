package seed

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// runnerMatrixTier is one parsed entry of build/runner-images/matrix.yaml.
type runnerMatrixTier struct {
	Backend     string
	Framework   string
	Model       string
	Engine      string
	EngineVer   string
	Platforms   []string
	Catalog     bool
	ReleaseTag  string
	RawID       string
	RawRevision string
}

type runnerMigrationCondition struct {
	Backend   string
	Framework string
	Model     string
	Engine    string
	EngineVer string
	Unknown   bool
}

type runnerMatrixDocument struct {
	Defaults struct {
		Platforms []string `yaml:"platforms"`
	} `yaml:"defaults"`
	Items []struct {
		ID        string   `yaml:"id"`
		Revision  string   `yaml:"revision"`
		Backend   string   `yaml:"backend"`
		Engine    string   `yaml:"engine"`
		Platforms []string `yaml:"platforms"`
		Catalog   *bool    `yaml:"catalog"`
	} `yaml:"items"`
}

func loadRunnerMatrixTiers(t *testing.T) []runnerMatrixTier {
	t.Helper()
	raw, err := os.ReadFile("../../../../build/runner-images/matrix.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc runnerMatrixDocument
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	grammar := releaseTagGrammar(t)
	tiers := make([]runnerMatrixTier, 0, len(doc.Items))
	for _, item := range doc.Items {
		platforms := item.Platforms
		if len(platforms) == 0 {
			platforms = doc.Defaults.Platforms
		}
		tag := item.ID + "-" + item.Revision
		match := grammar.FindStringSubmatch(tag)
		if match == nil {
			continue
		}
		groups := map[string]string{}
		for i, name := range grammar.SubexpNames() {
			if name != "" {
				groups[name] = match[i]
			}
		}
		engine := groups["engine"]
		if groups["llamacpp"] == "llama.cpp" {
			engine = "llama.cpp"
		}
		catalog := item.Catalog == nil || *item.Catalog
		tiers = append(tiers, runnerMatrixTier{
			Backend:     groups["backend"],
			Framework:   groups["fwver"],
			Model:       groups["model"],
			Engine:      engine,
			EngineVer:   groups["engver"],
			Platforms:   append([]string(nil), platforms...),
			Catalog:     catalog,
			ReleaseTag:  tag,
			RawID:       item.ID,
			RawRevision: item.Revision,
		})
	}
	return tiers
}

func parseMigrationCondition(t *testing.T, value string) runnerMigrationCondition {
	t.Helper()
	if strings.TrimSpace(value) == "unknown" {
		return runnerMigrationCondition{Unknown: true}
	}
	grammar := releaseTagGrammar(t)
	match := grammar.FindStringSubmatch(value + "-r0")
	if match == nil {
		t.Fatalf("migrate_when %q is not a runner tag prefix", value)
	}
	groups := map[string]string{}
	for i, name := range grammar.SubexpNames() {
		if name != "" {
			groups[name] = match[i]
		}
	}
	engine := groups["engine"]
	if groups["llamacpp"] == "llama.cpp" {
		engine = "llama.cpp"
	}
	return runnerMigrationCondition{
		Backend:   groups["backend"],
		Framework: groups["fwver"],
		Model:     groups["model"],
		Engine:    engine,
		EngineVer: groups["engver"],
	}
}

func compareDotVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		av, bv := 0, 0
		if i < len(as) {
			av, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			bv, _ = strconv.Atoi(bs[i])
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return 0
}

// comparePEP440 is a small, strict ordering for the versions used by the runner
// matrix: final > release candidate > earlier dev; post releases sort above the
// corresponding final. Local suffixes are compared lexically after the numeric
// release.
func comparePEP440(a, b string) int {
	parse := func(s string) (nums []int, preRank int, pre string, post int, dev int) {
		preRank = 3 // final
		dev = -1
		post = -1
		if at := strings.Index(s, ".post"); at >= 0 {
			post, _ = strconv.Atoi(s[at+5:])
			s = s[:at]
		}
		if at := strings.Index(s, ".dev"); at >= 0 {
			dev, _ = strconv.Atoi(s[at+4:])
			s = s[:at]
		}
		for _, marker := range []string{"a", "b", "rc"} {
			if at := strings.Index(s, marker); at >= 0 && !strings.ContainsAny(s[:at], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
				pre = s
				preRank = map[string]int{"a": 0, "b": 1, "rc": 2}[marker]
				s = s[:at]
				break
			}
		}
		for _, part := range strings.Split(s, ".") {
			n, _ := strconv.Atoi(part)
			nums = append(nums, n)
		}
		return
	}
	an, apr, apre, apost, adev := parse(a)
	bn, bpr, bpre, bpost, bdev := parse(b)
	for i := 0; i < len(an) || i < len(bn); i++ {
		av, bv := 0, 0
		if i < len(an) {
			av = an[i]
		}
		if i < len(bn) {
			bv = bn[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	rank := func(preRank, post, dev int) int {
		if post >= 0 {
			return 5
		}
		if dev >= 0 {
			return -1
		}
		return preRank
	}
	ar, br := rank(apr, apost, adev), rank(bpr, bpost, bdev)
	if ar < br {
		return -1
	}
	if ar > br {
		return 1
	}
	if ar == 2 {
		if apre < bpre {
			return -1
		}
		if apre > bpre {
			return 1
		}
	}
	if apost >= 0 && bpost >= 0 {
		if apost < bpost {
			return -1
		}
		if apost > bpost {
			return 1
		}
	}
	if adev >= 0 && bdev >= 0 {
		if adev < bdev {
			return -1
		}
		if adev > bdev {
			return 1
		}
	}
	return 0
}

func tierCoversPlatforms(tier []string, required []string) bool {
	have := map[string]bool{}
	for _, platform := range tier {
		have[platform] = true
	}
	for _, platform := range required {
		if !have[platform] {
			return false
		}
	}
	return true
}

func tierSatisfiesMigration(tier runnerMatrixTier, condition runnerMigrationCondition) bool {
	if condition.Unknown || !tier.Catalog {
		return false
	}
	if tier.Backend != condition.Backend || tier.Engine != condition.Engine {
		return false
	}
	if tier.Model != condition.Model {
		return false
	}
	if compareDotVersions(tier.Framework, condition.Framework) < 0 {
		return false
	}
	return comparePEP440(tier.EngineVer, condition.EngineVer) >= 0
}

func eligibleMigrationTiers(tiers []runnerMatrixTier, condition runnerMigrationCondition, platforms []string) []runnerMatrixTier {
	var eligible []runnerMatrixTier
	for _, tier := range tiers {
		if !tierSatisfiesMigration(tier, condition) {
			continue
		}
		if !tierCoversPlatforms(tier.Platforms, platforms) {
			continue
		}
		eligible = append(eligible, tier)
	}
	return eligible
}

type flaggedUpstreamException struct {
	Entry upstreamImageException
	Tier  runnerMatrixTier
}

func migrateFlaggedExceptions(t *testing.T, manifest upstreamImageManifest, tiers []runnerMatrixTier) []flaggedUpstreamException {
	t.Helper()
	var flagged []flaggedUpstreamException
	for _, entry := range manifest.Entries {
		condition := parseMigrationCondition(t, entry.MigrateWhen)
		for _, tier := range eligibleMigrationTiers(tiers, condition, entry.Platforms) {
			flagged = append(flagged, flaggedUpstreamException{Entry: entry, Tier: tier})
		}
	}
	return flagged
}

func TestUpstreamExceptionsHaveNoEligibleRunnerTierYet(t *testing.T) {
	tiers := loadRunnerMatrixTiers(t)
	manifest := loadUpstreamImageManifest(t)
	known := 0
	for _, entry := range manifest.Entries {
		if strings.TrimSpace(entry.MigrateWhen) != "unknown" {
			known++
		}
	}
	if known == 0 {
		t.Fatal("no exception has a parseable migrate_when condition; the matrix eligibility check would pass vacuously")
	}
	for _, flagged := range migrateFlaggedExceptions(t, manifest, tiers) {
		t.Errorf("%s (%s) has an eligible runner tier %s; migrate specs %v",
			flagged.Entry.Image, flagged.Entry.MigrateWhen, flagged.Tier.ReleaseTag, flagged.Entry.Specs)
	}
}

func TestMigrationEligibilityFlagsMatchingExceptionsAndLeavesUnrelatedOnesValid(t *testing.T) {
	tiers := loadRunnerMatrixTiers(t)
	manifest := loadUpstreamImageManifest(t)
	ascend := upstreamImageException{}
	for _, entry := range manifest.Entries {
		if strings.Contains(entry.Image, "quay.io/ascend/vllm-ascend@sha256:bd18973e") {
			ascend = entry
			break
		}
	}
	if ascend.Image == "" {
		t.Fatal("Ascend Qwen4 exception not found")
	}
	condition := parseMigrationCondition(t, ascend.MigrateWhen)
	if condition.Unknown {
		t.Fatalf("Ascend Qwen4 exception has unknown migrate_when: %s", ascend.MigrateWhen)
	}

	synthetic := runnerMatrixTier{
		Backend: "cann", Framework: "9.2", Model: "910b", Engine: "vllm", EngineVer: "0.32.0",
		Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: true, ReleaseTag: "cann9.2-910b-vllm0.32.0-r1",
	}
	single := upstreamImageManifest{Entries: []upstreamImageException{ascend}}
	flagged := migrateFlaggedExceptions(t, single, []runnerMatrixTier{synthetic})
	if len(flagged) != 1 || flagged[0].Entry.Image != ascend.Image {
		t.Fatalf("matching tier did not flag the Ascend Qwen4 exception: %+v", flagged)
	}
	all := migrateFlaggedExceptions(t, manifest, []runnerMatrixTier{synthetic})
	foundAscend := false
	for _, item := range all {
		if item.Entry.Image == ascend.Image {
			foundAscend = true
		}
	}
	if !foundAscend {
		t.Fatalf("full manifest eligibility check missed the Ascend Qwen4 exception: %+v", all)
	}

	unrelated := []runnerMatrixTier{
		{Backend: "cann", Framework: "9.2", Model: "a3", Engine: "vllm", EngineVer: "0.32.0", Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: true, ReleaseTag: "cann9.2-a3-vllm0.32.0-r1"},
		{Backend: "cann", Framework: "9.2", Model: "910b", Engine: "vllm", EngineVer: "0.32.0rc1", Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: true, ReleaseTag: "cann9.2-910b-vllm0.32.0rc1-r1"},
		{Backend: "cann", Framework: "9.2", Model: "910b", Engine: "vllm", EngineVer: "0.32.0", Platforms: []string{"linux/amd64"}, Catalog: true, ReleaseTag: "cann9.2-910b-vllm0.32.0-r1"},
		{Backend: "cann", Framework: "9.2", Model: "910b", Engine: "vllm", EngineVer: "0.32.0", Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: false, ReleaseTag: "cann9.2-910b-vllm0.32.0-r1"},
	}
	if got := eligibleMigrationTiers(unrelated, condition, ascend.Platforms); len(got) != 0 {
		t.Fatalf("unrelated tiers should leave the Ascend Qwen4 exception valid, got: %v", got)
	}
	if got := eligibleMigrationTiers(tiers, condition, ascend.Platforms); len(got) != 0 {
		t.Fatalf("current matrix unexpectedly satisfies the Ascend Qwen4 condition: %v", got)
	}
}

func TestMigrationComparisonOrdersPEP440Versions(t *testing.T) {
	ordered := []string{"0.30.0.dev1", "0.30.0rc2", "0.30.0", "0.30.0.post1"}
	for i := 0; i < len(ordered)-1; i++ {
		if got := comparePEP440(ordered[i], ordered[i+1]); got >= 0 {
			t.Errorf("comparePEP440(%q, %q) = %d, want < 0", ordered[i], ordered[i+1], got)
		}
		if got := comparePEP440(ordered[i+1], ordered[i]); got <= 0 {
			t.Errorf("comparePEP440(%q, %q) = %d, want > 0", ordered[i+1], ordered[i], got)
		}
	}
}
