package seed

import (
	"fmt"
	"os"
	"regexp"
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
		engineVer := groups["engver"]
		if groups["llamacpp"] == "llama.cpp" {
			engineVer = groups["llamabuild"]
		}
		catalog := item.Catalog == nil || *item.Catalog
		tiers = append(tiers, runnerMatrixTier{
			Backend:     groups["backend"],
			Framework:   groups["fwver"],
			Model:       groups["model"],
			Engine:      engine,
			EngineVer:   engineVer,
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
	engineVer := groups["engver"]
	if groups["llamacpp"] == "llama.cpp" {
		engineVer = groups["llamabuild"]
	}
	return runnerMigrationCondition{
		Backend:   groups["backend"],
		Framework: groups["fwver"],
		Model:     groups["model"],
		Engine:    engine,
		EngineVer: engineVer,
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

// runnerEngineVersion matches the engine version forms the release grammar
// can produce in the matrix: dotted numeric releases with optional numeric
// pre/post stages, the vLLM CUDA category prefix, numeric llama.cpp builds, and
// the date-stamped local suffixes already present in the matrix. Anything else
// is rejected instead of being silently compared as zero.
var runnerEngineVersion = regexp.MustCompile(`^(?:(1cat|b))?([0-9]+(?:\.[0-9]+)*)(?:(rc|\.dev|\.post)([0-9]+))?((?:\.[A-Za-z][0-9A-Za-z]*|\.[0-9]+)*)$`)

type parsedEngineVersion struct {
	build   bool
	numbers []int
	stage   int
	serial  int
	suffix  []versionSegment
}

type versionSegment struct {
	number  int
	numeric bool
	text    string
}

func parseEngineVersion(value string) (parsedEngineVersion, error) {
	match := runnerEngineVersion.FindStringSubmatch(value)
	if match == nil {
		return parsedEngineVersion{}, fmt.Errorf("unsupported engine version %q", value)
	}
	parsed := parsedEngineVersion{build: match[1] == "b"}
	for _, part := range strings.Split(match[2], ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			return parsedEngineVersion{}, fmt.Errorf("engine version %q: %w", value, err)
		}
		parsed.numbers = append(parsed.numbers, number)
	}
	parsed.stage = map[string]int{"": 2, "rc": 1, ".dev": 0, ".post": 3}[match[3]]
	if match[4] != "" {
		serial, err := strconv.Atoi(match[4])
		if err != nil {
			return parsedEngineVersion{}, fmt.Errorf("engine version %q serial: %w", value, err)
		}
		parsed.serial = serial
	}
	if parsed.build && (len(parsed.numbers) != 1 || match[3] != "" || match[5] != "") {
		return parsedEngineVersion{}, fmt.Errorf("unsupported build version %q", value)
	}
	if match[5] != "" {
		for _, part := range strings.Split(match[5][1:], ".") {
			if number, err := strconv.Atoi(part); err == nil {
				parsed.suffix = append(parsed.suffix, versionSegment{number: number, numeric: true, text: part})
				continue
			}
			parsed.suffix = append(parsed.suffix, versionSegment{text: strings.ToLower(part)})
		}
	}
	return parsed, nil
}

// comparePEP440 is a small, strict ordering for the versions used by the runner
// matrix: final > release candidate > earlier dev; post releases sort above the
// corresponding final. Numeric stage serials and local suffixes are compared
// in their natural order, so rc10 sorts after rc2.
func comparePEP440(a, b string) (int, error) {
	ap, err := parseEngineVersion(a)
	if err != nil {
		return 0, err
	}
	bp, err := parseEngineVersion(b)
	if err != nil {
		return 0, err
	}
	if ap.build != bp.build {
		return 0, fmt.Errorf("cannot compare build version %q with %q", a, b)
	}
	for i := 0; i < len(ap.numbers) || i < len(bp.numbers); i++ {
		av, bv := 0, 0
		if i < len(ap.numbers) {
			av = ap.numbers[i]
		}
		if i < len(bp.numbers) {
			bv = bp.numbers[i]
		}
		if av < bv {
			return -1, nil
		}
		if av > bv {
			return 1, nil
		}
	}
	if ap.stage < bp.stage {
		return -1, nil
	}
	if ap.stage > bp.stage {
		return 1, nil
	}
	if ap.serial < bp.serial {
		return -1, nil
	}
	if ap.serial > bp.serial {
		return 1, nil
	}
	for i := 0; i < len(ap.suffix) || i < len(bp.suffix); i++ {
		if i >= len(ap.suffix) {
			return -1, nil
		}
		if i >= len(bp.suffix) {
			return 1, nil
		}
		as, bs := ap.suffix[i], bp.suffix[i]
		if as.numeric && bs.numeric {
			if as.number < bs.number {
				return -1, nil
			}
			if as.number > bs.number {
				return 1, nil
			}
			continue
		}
		if as.numeric != bs.numeric {
			if as.numeric {
				return -1, nil
			}
			return 1, nil
		}
		if as.text < bs.text {
			return -1, nil
		}
		if as.text > bs.text {
			return 1, nil
		}
	}
	return 0, nil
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
	order, err := comparePEP440(tier.EngineVer, condition.EngineVer)
	if err != nil {
		return false
	}
	return order >= 0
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
		got, err := comparePEP440(ordered[i], ordered[i+1])
		if err != nil {
			t.Fatal(err)
		}
		if got >= 0 {
			t.Errorf("comparePEP440(%q, %q) = %d, want < 0", ordered[i], ordered[i+1], got)
		}
		got, err = comparePEP440(ordered[i+1], ordered[i])
		if err != nil {
			t.Fatal(err)
		}
		if got <= 0 {
			t.Errorf("comparePEP440(%q, %q) = %d, want > 0", ordered[i+1], ordered[i], got)
		}
	}
}

func TestMigrationComparisonOrdersReleaseCandidateSerialsNumerically(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"0.32.0rc10", "0.32.0rc2", 1},
		{"0.32.0rc2", "0.32.0rc10", -1},
	} {
		got, err := comparePEP440(tc.a, tc.b)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("comparePEP440(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	condition := parseMigrationCondition(t, "cann9.2-910b-vllm0.32.0rc2")
	tier := runnerMatrixTier{Backend: "cann", Framework: "9.2", Model: "910b", Engine: "vllm", EngineVer: "0.32.0rc10", Catalog: true}
	if !tierSatisfiesMigration(tier, condition) {
		t.Fatal("rc10 tier should meet the rc2 migration threshold")
	}
	reverseCondition := parseMigrationCondition(t, "cann9.2-910b-vllm0.32.0rc10")
	reverseTier := tier
	reverseTier.EngineVer = "0.32.0rc2"
	if tierSatisfiesMigration(reverseTier, reverseCondition) {
		t.Fatal("rc2 tier must not meet the rc10 migration threshold")
	}
}

func TestMigrationComparisonHandlesLlamaCppBuilds(t *testing.T) {
	tiers := loadRunnerMatrixTiers(t)
	byBuild := map[string]runnerMatrixTier{}
	for _, tier := range tiers {
		if tier.Engine == "llama.cpp" {
			byBuild[tier.EngineVer] = tier
		}
	}
	older, ok := byBuild["b11617"]
	if !ok {
		t.Fatal("matrix is missing metal15.0-llama.cpp-b11617")
	}
	newer, ok := byBuild["b12631"]
	if !ok {
		t.Fatal("matrix is missing metal15.0-llama.cpp-b12631")
	}
	if older.EngineVer == "" || newer.EngineVer == "" {
		t.Fatal("llama.cpp build number was not parsed from the matrix tag")
	}
	threshold := parseMigrationCondition(t, "metal15.0-llama.cpp-b12632")
	if threshold.Engine != "llama.cpp" || threshold.EngineVer != "b12632" {
		t.Fatalf("llama.cpp migrate_when parsed as %+v", threshold)
	}
	if tierSatisfiesMigration(older, threshold) || tierSatisfiesMigration(newer, threshold) {
		t.Fatal("neither b11617 nor b12631 should satisfy b12632")
	}
	ownThreshold := parseMigrationCondition(t, "metal15.0-llama.cpp-b12631")
	if !tierSatisfiesMigration(newer, ownThreshold) || tierSatisfiesMigration(older, ownThreshold) {
		t.Fatal("only b12631 should meet its own migration threshold")
	}
}

func TestMigrationComparisonRejectsUnsupportedEngineVersions(t *testing.T) {
	for _, value := range []string{
		"", "v0.32.0", "0.32.0-rc1", "0.32.0rc", "b", "b12x", "0.32.0.post",
		"1cat", "1cat1.5.1rc2", "0.32.0rc2.dev1",
	} {
		if _, err := comparePEP440(value, "0.32.0"); err == nil {
			t.Errorf("comparePEP440(%q) should reject unsupported form", value)
		}
	}
	if _, err := comparePEP440("b12631", "0.32.0"); err == nil {
		t.Error("comparePEP440 should reject comparing a llama.cpp build with a dotted engine release")
	}
}
