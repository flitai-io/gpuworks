package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api"
)

// The documentation lists every code the header can carry, in both languages.
func TestRefusalCodesAreDocumented(t *testing.T) {
	for _, page := range []string{"../../../docs/explanation/control-plane-cluster.md", "../../../docs-en/explanation/control-plane-cluster.md"} {
		raw, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if !strings.Contains(text, businessRefusalHeader) || !strings.Contains(text, "`business_refusals`") {
			t.Fatalf("%s names neither the header nor the health field", page)
		}
		for _, code := range businessRefusalCodes {
			if !strings.Contains(text, "`"+code+"`") {
				t.Errorf("%s does not list the refusal code %s", page, code)
			}
		}
	}
}

// TestReadinessRefusalHeaderIsAListedCode guards ADR 0153 decision 6: the
// refusal code api.WriteReadiness(w, false) writes directly (without going
// through businessRefusals.mark) must be listed in businessRefusalCodes, must
// not be persistent, and must carry Retry-After.
func TestReadinessRefusalHeaderIsAListedCode(t *testing.T) {
	rec := httptest.NewRecorder()
	api.WriteReadiness(rec, false)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	code := rec.Header().Get(businessRefusalHeader)
	if !slices.Contains(businessRefusalCodes, code) {
		t.Fatalf("WriteReadiness(false) wrote refusal header %q, which is not in businessRefusalCodes", code)
	}
	if proto.RefusalPersists(code) {
		t.Fatalf("WriteReadiness(false) refusal %q must not be persistent", code)
	}
	if got := rec.Header().Get("Retry-After"); got == "" {
		t.Fatalf("WriteReadiness(false) missing Retry-After header")
	}
}

// TestHAProxyReferenceConfigHealthCheckRules guards the HAProxy 2.2+ reference
// config in both language editions of control-plane-cluster.md (GWKS-993):
// `http-check expect` uses `hdr name <header>` (not `header` and not `-i`),
// and the persistent-refusal regex stays in lockstep with proto.RefusalPersists.
func TestHAProxyReferenceConfigHealthCheckRules(t *testing.T) {
	validMatchKeywords := []string{"status", "rstatus", "string", "rstring", "string-lf", "hdr", "fhdr", "min-recv", "comment"}
	validHdrMethods := []string{"str", "beg", "end", "sub", "reg"}
	refusalHeaderLower := strings.ToLower(businessRefusalHeader)

	for _, page := range []string{"../../../docs/explanation/control-plane-cluster.md", "../../../docs-en/explanation/control-plane-cluster.md"} {
		raw, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		blocks := extractFencedCodeBlocks(string(raw), "haproxy")
		if len(blocks) == 0 {
			t.Fatalf("%s has no haproxy fenced code block", page)
		}

		var sawStatus200, sawStatus503, sawHdrPresence bool
		var persistentPattern string
		for _, block := range blocks {
			for _, line := range strings.Split(block, "\n") {
				fields := strings.Fields(line)
				if len(fields) < 3 || fields[0] != "http-check" || fields[1] != "expect" {
					continue
				}
				args := fields[2:]
				negated := false
				if len(args) > 0 && args[0] == "!" {
					negated = true
					args = args[1:]
				}
				if len(args) == 0 || !slices.Contains(validMatchKeywords, args[0]) {
					t.Fatalf("%s: invalid http-check expect match keyword in %q", page, strings.TrimSpace(line))
				}
				switch args[0] {
				case "status":
					if !negated && len(args) == 2 && args[1] == "200" {
						sawStatus200 = true
					}
					if !negated && len(args) == 2 && args[1] == "503" {
						sawStatus503 = true
					}
				case "hdr", "fhdr":
					nameVal, valMeth, valPat := parseHAProxyExpectHdr(t, page, line, args[1:], validHdrMethods)
					if nameVal != refusalHeaderLower {
						continue
					}
					if !negated && valPat == "" {
						sawHdrPresence = true
					}
					if negated && valMeth == "reg" && valPat != "" {
						persistentPattern = valPat
					}
				}
			}
		}

		if !sawStatus200 || !sawStatus503 || !sawHdrPresence || persistentPattern == "" {
			t.Fatalf("%s: missing expected HAProxy readyz rules (status200=%v status503=%v hdrPresence=%v persistentPattern=%q)",
				page, sawStatus200, sawStatus503, sawHdrPresence, persistentPattern)
		}
		re, err := regexp.Compile(persistentPattern)
		if err != nil {
			t.Fatalf("%s: invalid persistent-refusal regex %q: %v", page, persistentPattern, err)
		}
		for _, code := range businessRefusalCodes {
			want := proto.RefusalPersists(code)
			if got := re.MatchString(code); got != want {
				t.Errorf("%s: persistent-refusal regex %q match(%q) = %v, want %v", page, persistentPattern, code, got, want)
			}
		}
	}
}

func extractFencedCodeBlocks(doc, lang string) []string {
	var blocks []string
	var cur []string
	inBlock := false
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			if strings.HasPrefix(trimmed, "```"+lang) && (len(trimmed) == len("```"+lang) || trimmed[len("```"+lang)] == ' ') {
				inBlock = true
				cur = nil
			}
			continue
		}
		if trimmed == "```" {
			blocks = append(blocks, strings.Join(cur, "\n"))
			inBlock = false
			continue
		}
		cur = append(cur, line)
	}
	return blocks
}

func parseHAProxyExpectHdr(t *testing.T, page, line string, args, validMethods []string) (name, valMeth, valPat string) {
	t.Helper()
	if len(args) < 2 || (args[0] != "name" && args[0] != "name-lf") {
		t.Fatalf("%s: http-check expect hdr must start with name|name-lf in %q", page, strings.TrimSpace(line))
	}
	i := 1
	if i < len(args) && args[i] == "-m" {
		if i+1 >= len(args) || !slices.Contains(validMethods, args[i+1]) {
			t.Fatalf("%s: invalid hdr name -m method in %q", page, strings.TrimSpace(line))
		}
		i += 2
	}
	if i >= len(args) || strings.HasPrefix(args[i], "-") {
		t.Fatalf("%s: unexpected option or missing header name %q in %q", page, strings.Join(args[i:], " "), strings.TrimSpace(line))
	}
	name = args[i]
	i++
	if i == len(args) {
		return name, "", ""
	}
	if args[i] != "value" && args[i] != "value-lf" {
		t.Fatalf("%s: unexpected token %q after hdr name in %q", page, args[i], strings.TrimSpace(line))
	}
	i++
	valMeth = "str"
	if i < len(args) && args[i] == "-m" {
		if i+1 >= len(args) || !slices.Contains(validMethods, args[i+1]) {
			t.Fatalf("%s: invalid hdr value -m method in %q", page, strings.TrimSpace(line))
		}
		valMeth = args[i+1]
		i += 2
	}
	if i != len(args)-1 || strings.HasPrefix(args[i], "-") {
		t.Fatalf("%s: invalid hdr value pattern in %q", page, strings.TrimSpace(line))
	}
	return name, valMeth, args[i]
}
