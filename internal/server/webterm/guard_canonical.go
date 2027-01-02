package webterm

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/hex"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// CanonResult holds the normalized command, its split segments, any decoded
// inline payloads, and obfuscation signals observed during normalization.
type CanonResult struct {
	Original        string
	Normalized      string
	Segments        []string
	DecodedPayloads []string

	ObfuscationQuotes    bool
	ObfuscationAnsiC     bool
	ObfuscationVarConcat bool
	ObfuscationIFS       bool
	ObfuscationWildcard  bool
	HasInlineEncoded     bool
}

// Canonicalize strips common shell obfuscation tricks while recording signals
// that an attempt was made to disguise the command.
func Canonicalize(cmd string) CanonResult {
	res := CanonResult{Original: cmd}
	s := strings.TrimSpace(cmd)
	if s == "" {
		return res
	}

	if strings.Contains(s, "${IFS}") || strings.Contains(s, "$IFS") {
		res.ObfuscationIFS = true
	}
	if hasWildcardBinary(s) {
		res.ObfuscationWildcard = true
	}

	s2, ansiFound := expandAnsiC(s)
	s2, printfFound := expandPrintf(s2)
	res.ObfuscationAnsiC = ansiFound || printfFound

	s3, quoteObf := stripSplitQuotesAndEscapes(s2)
	res.ObfuscationQuotes = quoteObf

	s3 = strings.ReplaceAll(s3, "${IFS}", " ")
	s3 = strings.ReplaceAll(s3, "$IFS", " ")

	s4, varObf := detectAndFoldVarConcat(s3)
	res.ObfuscationVarConcat = varObf

	res.Normalized = collapseSpaces(s4)
	res.Segments = splitCommandSegments(res.Normalized)

	decoded := peekEncodedPayloads(res.Normalized)
	if len(decoded) > 0 {
		res.HasInlineEncoded = true
		res.DecodedPayloads = decoded
	}
	return res
}

func hasWildcardBinary(s string) bool {
	for _, f := range strings.Fields(s) {
		if strings.HasPrefix(f, "/") && (strings.Contains(f, "?") || strings.Contains(f, "[")) {
			if strings.Contains(f, "/bin/") || strings.Contains(f, "/usr/") || strings.HasPrefix(f, "/???") || strings.Count(f, "?") >= 2 {
				return true
			}
		}
	}
	return false
}

var rePrintfEscapes = regexp.MustCompile("(?:\\$\\(|`)\\s*printf\\s+(?:'((?:[^'\\\\]|\\\\x[0-9a-fA-F]{2}|\\\\[0-7]{3})*)'|\"((?:[^\"\\\\]|\\\\x[0-9a-fA-F]{2}|\\\\[0-7]{3})*)\")\\s*(?:\\)|`)")

// expandPrintf replaces $(printf '\x63\x75...') by the word it spells. Text with
// unprintable characters, such as a terminal colour, stays as it is.
func expandPrintf(s string) (string, bool) {
	if !strings.Contains(s, "printf") {
		return s, false
	}
	found := false
	s = rePrintfEscapes.ReplaceAllStringFunc(s, func(m string) string {
		sub := rePrintfEscapes.FindStringSubmatch(m)
		word, escaped := decodeAnsiCInner(sub[1] + sub[2])
		if !escaped || strings.ContainsFunc(word, func(r rune) bool { return r < ' ' || r > '~' }) {
			return m
		}
		found = true
		return word
	})
	return s, found
}

func expandAnsiC(s string) (string, bool) {
	if !strings.Contains(s, "$'") {
		return s, false
	}
	var out strings.Builder
	out.Grow(len(s))
	found := false
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '$' && s[i+1] == '\'' {
			end := i + 2
			for end < len(s) {
				if s[end] == '\\' && end+1 < len(s) {
					end += 2
					continue
				}
				if s[end] == '\'' {
					break
				}
				end++
			}
			if end < len(s) && s[end] == '\'' {
				decoded, hasEsc := decodeAnsiCInner(s[i+2 : end])
				if hasEsc {
					found = true
				}
				out.WriteString(decoded)
				i = end + 1
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String(), found
}

func decodeAnsiCInner(s string) (string, bool) {
	var out strings.Builder
	hasEsc := false
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'x', 'X':
				if i+3 < len(s) {
					if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
						out.WriteByte(byte(v))
						hasEsc = true
						i += 4
						continue
					}
				}
			case '0', '1', '2', '3', '4', '5', '6', '7':
				j := i + 1
				for j < len(s) && j < i+4 && s[j] >= '0' && s[j] <= '7' {
					j++
				}
				if v, err := strconv.ParseUint(s[i+1:j], 8, 8); err == nil {
					out.WriteByte(byte(v))
					hasEsc = true
					i = j
					continue
				}
			case 'n':
				out.WriteByte('\n')
				i += 2
				continue
			case 't':
				out.WriteByte('\t')
				i += 2
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String(), hasEsc
}

func stripSplitQuotesAndEscapes(s string) (string, bool) {
	obf := false
	if strings.Contains(s, "''") || strings.Contains(s, `""`) {
		for _, tok := range strings.Fields(s) {
			if (strings.Contains(tok, "''") || strings.Contains(tok, `""`)) &&
				!strings.HasPrefix(tok, "-d") && !strings.Contains(tok, "=") && len(tok) > 2 {
				obf = true
				break
			}
		}
	}

	escAlpha := 0
	var b strings.Builder
	b.Grow(len(s))
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && !inSingle && i+1 < len(s) {
			nxt := s[i+1]
			if (nxt >= 'a' && nxt <= 'z') || (nxt >= 'A' && nxt <= 'Z') {
				escAlpha++
				b.WriteByte(nxt)
				i++
				continue
			}
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			if i > 0 && i+1 < len(s) && isAlphaNum(s[i-1]) && isAlphaNum(s[i+1]) {
				obf = true
				continue
			}
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			if i > 0 && i+1 < len(s) && isAlphaNum(s[i-1]) && isAlphaNum(s[i+1]) {
				obf = true
				continue
			}
		}
		b.WriteByte(c)
	}
	if escAlpha >= 2 {
		obf = true
	}
	out := b.String()
	clean := collapseMidTokenEmptyQuotes(out)
	if clean != out {
		obf = true
	}
	return clean, obf
}

func collapseMidTokenEmptyQuotes(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if i+1 < len(s) && ((s[i] == '\'' && s[i+1] == '\'') || (s[i] == '"' && s[i+1] == '"')) {
			prev := i > 0 && (isAlphaNum(s[i-1]) || s[i-1] == '/' || s[i-1] == '-')
			next := i+2 < len(s) && (isAlphaNum(s[i+2]) || s[i+2] == '/' || s[i+2] == '-')
			if prev || next {
				i += 2
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func isAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func detectAndFoldVarConcat(s string) (string, bool) {
	vars := map[string]string{}
	shortAssigns := 0
	for _, p := range splitCommandSegments(s) {
		for _, tok := range strings.Fields(p) {
			eq := strings.IndexByte(tok, '=')
			if eq > 0 && eq <= 8 {
				name := tok[:eq]
				val := strings.Trim(tok[eq+1:], `"'`)
				if isSimpleVarName(name) && len(val) > 0 && len(val) <= 32 {
					vars[name] = val
					if len(val) <= 6 {
						shortAssigns++
					}
				}
			}
		}
	}
	if len(vars) == 0 {
		return s, false
	}

	concatFound := false
	for i := 0; i < len(s)-2; i++ {
		if s[i] == '$' {
			j := i + 1
			if j < len(s) && s[j] == '{' {
				k := strings.IndexByte(s[j:], '}')
				if k > 1 {
					j = j + k + 1
				}
			} else {
				for j < len(s) && (isAlphaNum(s[j]) || s[j] == '_') {
					j++
				}
			}
			if j < len(s) && s[j] == '$' {
				concatFound = true
				break
			}
		}
	}
	if !concatFound && shortAssigns < 2 {
		return s, false
	}

	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := s
	for _, k := range keys {
		v := vars[k]
		out = strings.ReplaceAll(out, "${"+k+"}", v)
		out = replaceBareVar(out, k, v)
	}
	return out, concatFound || (out != s && shortAssigns >= 2)
}

func replaceBareVar(s, name, val string) string {
	target := "$" + name
	var out strings.Builder
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], target) {
			end := i + len(target)
			if end == len(s) || (!isAlphaNum(s[end]) && s[end] != '_') {
				out.WriteString(val)
				i = end
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func isSimpleVarName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 && c >= '0' && c <= '9' {
			return false
		}
		if !isAlphaNum(c) && c != '_' {
			return false
		}
	}
	return true
}

func collapseSpaces(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r == '\n' || r == '\r' {
			out.WriteByte('\n')
			prevSpace = true
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				out.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		out.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(out.String())
}

// splitCommandSegments splits on ;, &&, ||, and newlines outside quotes while
// keeping pipes intact so download-and-execute chains are scored as one unit.
func splitCommandSegments(s string) []string {
	var segs []string
	var cur strings.Builder
	inS, inD := false, false
	flush := func() {
		t := strings.TrimSpace(cur.String())
		if t != "" {
			segs = append(segs, t)
		}
		cur.Reset()
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && !inS && i+1 < len(s) {
			cur.WriteByte(c)
			cur.WriteByte(s[i+1])
			i++
			continue
		}
		if c == '\'' && !inD {
			inS = !inS
			cur.WriteByte(c)
			continue
		}
		if c == '"' && !inS {
			inD = !inD
			cur.WriteByte(c)
			continue
		}
		if !inS && !inD {
			if c == ';' || c == '\n' {
				flush()
				continue
			}
			if (c == '&' && i+1 < len(s) && s[i+1] == '&') || (c == '|' && i+1 < len(s) && s[i+1] == '|') {
				flush()
				i++
				continue
			}
		}
		cur.WriteByte(c)
	}
	flush()
	if len(segs) == 0 {
		return []string{s}
	}
	return segs
}

func peekEncodedPayloads(s string) []string {
	low := strings.ToLower(s)
	hasB64Hint := strings.Contains(low, "base64") || strings.Contains(low, "b64decode") || strings.Contains(low, "decode64")
	hasHexHint := strings.Contains(low, "xxd -r") || strings.Contains(low, "fromhex") || strings.Contains(low, "unhexlify")
	hasRevHint := strings.Contains(low, "| rev") || strings.Contains(low, "|rev")

	var out []string
	seen := map[string]bool{}
	add := func(dec string) {
		dec = strings.TrimSpace(dec)
		if len(dec) < 6 || !isMostlyPrintable(dec) {
			return
		}
		if !seen[dec] {
			seen[dec] = true
			out = append(out, dec)
		}
	}

	if hasB64Hint {
		for _, tok := range extractQuotedAndPlainTokens(s) {
			if len(tok) >= 12 && len(tok) <= 8192 && isLikelyBase64(tok) {
				if raw, err := decodeFlexibleBase64(tok); err == nil {
					if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
						if gr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
							unzipped, _ := io.ReadAll(io.LimitReader(gr, 4096))
							_ = gr.Close()
							if len(unzipped) > 0 {
								add(string(unzipped))
								continue
							}
						}
					}
					decStr := strings.TrimSpace(string(raw))
					add(decStr)
					if len(decStr) >= 12 && len(decStr) <= 8192 && isLikelyBase64(decStr) {
						if raw2, err2 := decodeFlexibleBase64(decStr); err2 == nil {
							add(string(raw2))
						}
					}
				}
			}
		}
	}
	if hasHexHint {
		for _, tok := range extractQuotedAndPlainTokens(s) {
			if len(tok) >= 16 && len(tok) <= 8192 && len(tok)%2 == 0 && isHex(tok) {
				if raw, err := hex.DecodeString(tok); err == nil {
					add(string(raw))
				}
			}
		}
	}
	if hasRevHint {
		for _, tok := range extractQuotedAndPlainTokens(s) {
			if len(tok) >= 8 && len(tok) <= 2048 {
				add(reverseString(tok))
			}
		}
	}
	return out
}

func extractQuotedAndPlainTokens(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' || s[i] == '"' {
			q := s[i]
			j := i + 1
			for j < len(s) && s[j] != q {
				j++
			}
			if j < len(s) {
				out = append(out, s[i+1:j])
				i = j
			}
		}
	}
	for _, f := range strings.Fields(s) {
		out = append(out, strings.Trim(f, `"'();<>|&`))
	}
	return out
}

func isLikelyBase64(s string) bool {
	if len(s) < 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '+' || c == '/' || c == '=' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func decodeFlexibleBase64(s string) ([]byte, error) {
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "=")); err == nil {
		return raw, nil
	}
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func reverseString(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

func isMostlyPrintable(s string) bool {
	runes := []rune(s)
	if len(runes) == 0 {
		return false
	}
	good := 0
	for _, r := range runes {
		if r == '\n' || r == '\r' || r == '\t' || (r >= 32 && r <= 126) {
			good++
		}
	}
	return float64(good)/float64(len(runes)) >= 0.85
}
