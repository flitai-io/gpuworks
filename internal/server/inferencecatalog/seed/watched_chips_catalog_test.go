package seed

import (
	"regexp/syntax"
	"strings"
	"testing"
	"unicode"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/hardwarecatalog"
)

// literalHasAlnumRun reports whether an AST subtree contains a literal run of
// at least two ASCII letters/digits (checking only OpLiteral, never OpCharClass,
// so boundary alternations like (^|[^A-Za-z0-9]) are cleanly skipped).
func literalHasAlnumRun(re *syntax.Regexp) bool {
	if re == nil {
		return false
	}
	if re.Op == syntax.OpLiteral {
		run := 0
		for _, r := range re.Rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				run++
				if run >= 2 {
					return true
				}
			} else {
				run = 0
			}
		}
		return false
	}
	for _, sub := range re.Sub {
		if literalHasAlnumRun(sub) {
			return true
		}
	}
	return false
}

// expandModelAlternates recursively splits OpAlternate nodes whose branches
// represent distinct model names (at least two branches containing >=2
// alphanumeric literal chars) while preserving all surrounding AST context
// (outer flags, boundary groups, and vendor prefixes). OpQuest and character
// classes are never expanded.
func expandModelAlternates(re *syntax.Regexp) []*syntax.Regexp {
	if re == nil {
		return nil
	}
	switch re.Op {
	case syntax.OpAlternate:
		modelBranches := 0
		for _, sub := range re.Sub {
			if literalHasAlnumRun(sub) {
				modelBranches++
			}
		}
		if modelBranches >= 2 {
			var out []*syntax.Regexp
			for _, sub := range re.Sub {
				out = append(out, expandModelAlternates(sub)...)
			}
			return out
		}
		return []*syntax.Regexp{re}
	case syntax.OpConcat:
		acc := []*syntax.Regexp{{Op: syntax.OpConcat, Flags: re.Flags}}
		for _, sub := range re.Sub {
			variants := expandModelAlternates(sub)
			if len(variants) == 1 {
				for _, node := range acc {
					node.Sub = append(node.Sub, variants[0])
				}
				continue
			}
			var next []*syntax.Regexp
			for _, base := range acc {
				for _, v := range variants {
					clone := &syntax.Regexp{Op: syntax.OpConcat, Flags: base.Flags, Sub: append([]*syntax.Regexp(nil), base.Sub...)}
					clone.Sub = append(clone.Sub, v)
					next = append(next, clone)
				}
			}
			acc = next
		}
		return acc
	case syntax.OpCapture:
		variants := expandModelAlternates(re.Sub[0])
		out := make([]*syntax.Regexp, 0, len(variants))
		for _, v := range variants {
			out = append(out, &syntax.Regexp{Op: syntax.OpCapture, Flags: re.Flags, Cap: re.Cap, Name: re.Name, Sub: []*syntax.Regexp{v}})
		}
		return out
	default:
		return []*syntax.Regexp{re}
	}
}

func catalogGPUsForEval() []chipmatch.GPU {
	rows := hardwarecatalog.List()
	out := make([]chipmatch.GPU, 0, len(rows))
	for _, row := range rows {
		out = append(out, chipmatch.GPU{
			Vendor: row.Vendor,
			Name:   accelerator.NormalizeGPUName(row.Name),
			CC:     row.CC,
			ArchID: row.ArchID,
		})
	}
	return out
}

// TestSeedNamedPredicatesReachableByCatalog ensures every model branch declared
// in a built-in spec's gpus.name or gpus.arch_id is reachable by at least one
// card in hardwarecatalog.List(). Context-preserving AST splitting catches newly
// added named chips (e.g. a new |MI400X branch) without fragile regex parsing.
func TestSeedNamedPredicatesReachableByCatalog(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	gpus := catalogGPUsForEval()
	// Deliberate catalog-level aliases or form-factor names that intentionally
	// share an existing static catalog card (e.g. DGX Station -> GB300,
	// Beethoven -> PPU ZW810E).
	exemptBranches := map[string]bool{
		"Station":   true,
		"Beethoven": true,
	}

	seen := map[string]bool{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if spec.GPUs.Name == "" && spec.GPUs.ArchID == "" {
				continue
			}
			key := spec.GPUs.Vendor + "\x00" + spec.GPUs.CC + "\x00" + spec.GPUs.Name + "\x00" + spec.GPUs.ArchID
			if seen[key] {
				continue
			}
			seen[key] = true

			var branches []string
			if spec.GPUs.Name != "" {
				parsed, err := syntax.Parse(spec.GPUs.Name, syntax.Perl)
				if err != nil {
					t.Fatalf("%s/%s invalid gpus.name regex %q: %v", model.ModelID, spec.Name, spec.GPUs.Name, err)
				}
				for _, variant := range expandModelAlternates(parsed) {
					branches = append(branches, variant.String())
				}
			} else {
				branches = []string{""}
			}

			for _, branch := range branches {
				skip := false
				for token := range exemptBranches {
					if strings.Contains(branch, token) {
						skip = true
						break
					}
				}
				if skip {
					continue
				}
				pred := chipmatch.Predicate{
					Vendor: spec.GPUs.Vendor,
					CC:     spec.GPUs.CC,
					Name:   branch,
					ArchID: spec.GPUs.ArchID,
				}
				matched := false
				for _, gpu := range gpus {
					if chipmatch.Evaluate(gpu, pred).Matched {
						matched = true
						break
					}
				}
				if !matched {
					t.Errorf("seed predicate branch unreachable by hardwarecatalog: %s/%s vendor=%s cc=%q arch_id=%q branch=%q (full=%q)",
						model.ModelID, spec.Name, pred.Vendor, pred.CC, pred.ArchID, branch, spec.GPUs.Name)
				}
			}
		}
	}
}

// TestSeedCatalogReachabilityAndBoundaries guards that static catalog cards and
// their alias resolutions match the untouched built-in seed predicates without
// widening deployment/scheduling regexes (ADR 0009 decisions 10-11).
func TestSeedSubstringBoundaryAudit(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	countMatches := func(vendor, name string, cc float64, archID string) int {
		gpu := chipmatch.GPU{Vendor: vendor, Name: accelerator.NormalizeGPUName(name), CC: cc, ArchID: archID}
		hits := 0
		for _, model := range catalog.Models {
			for _, spec := range model.Specs {
				pred := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, CC: spec.GPUs.CC, Name: spec.GPUs.Name, ArchID: spec.GPUs.ArchID}
				if chipmatch.Evaluate(gpu, pred).Matched {
					hits++
				}
			}
		}
		return hits
	}

	// PPU: PPU M890 matches the generic PPU suite; short "M890" resolves to it via catalog alias.
	ppuFull := countMatches("ppu", "PPU M890", 0, "")
	if ppuFull < 180 {
		t.Fatalf("PPU M890 matched %d specs, want >=180", ppuFull)
	}
	if hit, ok := hardwarecatalog.LookupByNameOrAlias("M890"); !ok || hit.Name != "PPU M890" {
		t.Fatalf("LookupByNameOrAlias(M890) = (%+v, %v), want PPU M890", hit, ok)
	}
	// PPU M890P reaches its dedicated M890P specs via canonical catalog name & alias.
	if hit, ok := hardwarecatalog.LookupByNameOrAlias("M890P"); !ok || hit.Name != "PPU M890P" {
		t.Fatalf("LookupByNameOrAlias(M890P) = (%+v, %v), want PPU M890P", hit, ok)
	}
	for modelID := range m890pModelSources {
		_, spec := catalogSpec(t, modelID, m890pSpecName)
		pred := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, Name: spec.GPUs.Name, CC: spec.GPUs.CC}
		if !chipmatch.Evaluate(chipmatch.GPU{Vendor: "ppu", Name: accelerator.NormalizeGPUName("PPU M890P")}, pred).Matched {
			t.Errorf("catalog card PPU M890P failed to match dedicated spec %s/%s", modelID, m890pSpecName)
		}
		if chipmatch.Evaluate(chipmatch.GPU{Vendor: "ppu", Name: accelerator.NormalizeGPUName("PPU M890")}, pred).Matched {
			t.Errorf("catalog card PPU M890 unexpectedly matched M890P-only spec %s/%s", modelID, m890pSpecName)
		}
	}
	for _, bogus := range []string{"XM890", "M8900", "M890X", "ZW8100"} {
		if got := countMatches("ppu", bogus, 0, ""); got != 0 {
			t.Errorf("bogus PPU name %q matched %d specs, want 0", bogus, got)
		}
	}

	// Kunlunxin: canonical catalog card hits P800 PCIe specs; short "P800" resolves via alias.
	if got := countMatches("kunlunxin", "Kunlunxin P800 PCIe", 0, ""); got < 2 {
		t.Errorf("Kunlunxin P800 PCIe matched %d specs, want >=2", got)
	}
	if hit, ok := hardwarecatalog.LookupByNameOrAlias("P800"); !ok || hit.Name != "Kunlunxin P800 PCIe" {
		t.Fatalf("LookupByNameOrAlias(P800) = (%+v, %v), want Kunlunxin P800 PCIe", hit, ok)
	}
	for _, bogus := range []string{"P8000", "P800 OAM", "P800 PCIe-compatible"} {
		if got := countMatches("kunlunxin", bogus, 0, ""); got != 0 {
			t.Errorf("rejected Kunlunxin name %q matched %d specs, want 0", bogus, got)
		}
	}

	// Hygon: normalized Hygon K100 equals K100; BW100/BW105 match; K500 & BW1000X stay 0.
	if a, b := countMatches("hygon", "Hygon K100", 0, ""), countMatches("hygon", "K100", 0, ""); a != b || a < 40 {
		t.Errorf("Hygon K100=%d vs K100=%d, want equal and >=40", a, b)
	}
	if got := countMatches("hygon", "Hygon BW105", 0, ""); got < 40 {
		t.Errorf("Hygon BW105 matched %d specs, want >=40", got)
	}
	for _, rejected := range []string{"Hygon K500", "BW1000X"} {
		if got := countMatches("hygon", rejected, 0, ""); got != 0 {
			t.Errorf("rejected Hygon name %q matched %d specs, want 0", rejected, got)
		}
	}

	// Ascend: 910C hits built-in 910C specs; 910C3 resolves to Ascend 910C via alias without widening seed regexes.
	if got := countMatches("ascend", "Ascend 910C", 0, ""); got < 100 {
		t.Errorf("Ascend 910C matched %d specs, want >=100", got)
	}
	if hit, ok := hardwarecatalog.LookupByNameOrAlias("910C3"); !ok || hit.Name != "Ascend 910C" {
		t.Fatalf("LookupByNameOrAlias(910C3) = (%+v, %v), want Ascend 910C", hit, ok)
	}
}
