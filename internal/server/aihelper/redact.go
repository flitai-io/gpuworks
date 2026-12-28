package aihelper

import (
	"regexp"
	"strings"

	"gpuworks.ai/gpuworks/internal/commandlog"
)

// sensitiveKey matches field names whose string values never reach the
// model: tokens, secrets, passwords, keys and credentials (a node's agent
// token is one of them; "prompt_tokens" and "has_ssh_credential" are not -
// the first is a count, the second not a string). Value-bearing suffixes on
// private_key, ssh_key, secret_key, and api_key (such as private_key_pem or
// ssh_key_content) match without falsely redacting metadata fields such as
// api_key_name, api_key_prefix, api_key_id, ssh_key_fingerprint, ssh_key_type,
// or ssh_key_path.
var sensitiveKey = regexp.MustCompile(`(?i)(?:(?:^|[_-])(?:token|secret|password|passwd|passphrase|api[_-]?key|access[_-]?key(?:[_-]?id)?|private[_-]?key|ssh[_-]?key|secret[_-]?key|credential|authorization|cookie)s?$|(?:^|[_-])(?:private[_-]?key|ssh[_-]?key|secret[_-]?key|api[_-]?key)[_-](?:pem|value|val|data|content|contents|material|body|raw|secret|blob|b64|base64|encoded|text|str|string)$)`)

// sensitiveFlag matches a command-line flag whose value is a secret:
// "--api-key", "--hf-token", "--auth", "--authorization", "--key", "-password";
// "--tokenizer" and "--max-num-batched-tokens" (a count) stay readable.
var sensitiveFlag = regexp.MustCompile(`(?i)^--?(?:(?:[a-z0-9]+[-_.])*(?:token|(?:secret|password|passwd|passphrase|api[_-]?key|access[_-]?key(?:[_-]?id)?|private[_-]?key(?:[_-]?pem)?|ssh[_-]?key|secret[_-]?key|credential)s?|authorization|auth)|key)$`)

// Secrets written inside a string beyond what commandlog.Redact covers:
// auth/key/env/header flags and mount option assignments ("password=..,hard").
// URL userinfo, query secrets, known token shapes, and prose-safe Bearer/Basic
// values are handled by commandlog.Redact.
var (
	inlineFlag      = regexp.MustCompile(`(?i)(^|[\s"'(\[{,;])(--?(?:(?:[a-z0-9]+[-_.])*(?:token|(?:secret|password|passwd|passphrase|api[_-]?key|access[_-]?key(?:[_-]?id)?|private[_-]?key(?:[_-]?pem)?|ssh[_-]?key|secret[_-]?key|credential)s?|authorization|auth)|key))(=|[ \t]+)(<redacted>|'[^'\n]*'|"[^"\n]*"|[^\s"',;)}|&]+)`)
	inlineFlagNext  = regexp.MustCompile(`^([ \t]+)(<redacted>|'[^'\n]*'|"[^"\n]*"|[^\s"',;)}|&]+)`)
	inlineEnvHeader = regexp.MustCompile(`(^|[\s"'(\[{,;])(-e|--env|-H|--header)(=|[ \t]+)([A-Za-z_][A-Za-z0-9_]*=(?:'[^'\n]*'|"[^"\n]*"|[^\s"',;)}|&]+)|'[^'\n]*'|"[^"\n]*"|[^\s"',;)}|&]+)`)
	inlineAssign    = regexp.MustCompile(`(?i)((?:^|[\s,;"'])[a-z0-9_]*(?:token|secret|password|passwd|passphrase|api_?key|access_?key(?:_id)?|private_?key(?:_?pem)?|ssh_?key|secret_?key|credential|authorization)s?)=(?:(?:bearer|basic)[ \t]+[^\s,;"']+|'[^'\n]*'|"[^"\n]*"|[^\s,;"']+)`)
	numeric         = regexp.MustCompile(`^[0-9.]+$`)
)

const redacted = "[redacted]"

// redact replaces every secret the answer carries: the string value of a
// sensitive field, the value of a {name, value} pair whose name is
// sensitive, the argument after a sensitive flag in an argv array, and the
// secrets written inside strings.
func redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if s, ok := x.(string); ok && s != "" && sensitiveKey.MatchString(k) {
				t[k] = redacted
				continue
			}
			t[k] = redact(x)
		}
		if name, ok := pairName(t); ok && sensitiveKey.MatchString(name) {
			if s, ok := t["value"].(string); ok && s != "" {
				t["value"] = redacted
			}
		}
	case []any:
		redactValues := false
		firstValue := false
		nextKind := "" // "env" or "header"
		for i := range t {
			if nextKind != "" {
				if s, ok := t[i].(string); ok {
					if nextKind == "env" {
						t[i] = redactEnvAssignment(s, redacted)
					} else {
						t[i] = redactHeaderValue(s, redacted)
					}
					nextKind = ""
					continue
				}
				nextKind = ""
			}
			if redactValues {
				if s, ok := t[i].(string); ok && !strings.HasPrefix(s, "--") && (firstValue || !strings.HasPrefix(s, "-")) {
					if s != "" {
						t[i] = redacted
					}
					firstValue = false
					continue
				}
				redactValues = false
				firstValue = false
			}
			if flag, ok := t[i].(string); ok {
				switch flag {
				case "-e", "--env":
					nextKind = "env"
					continue
				case "-H", "--header":
					nextKind = "header"
					continue
				}
				if rest, ok := cutPrefixAny(flag, "--env=", "-e="); ok {
					prefix := flag[:len(flag)-len(rest)]
					t[i] = prefix + redactEnvAssignment(rest, redacted)
					continue
				}
				if rest, ok := cutPrefixAny(flag, "--header=", "-H="); ok {
					prefix := flag[:len(flag)-len(rest)]
					t[i] = prefix + redactHeaderValue(rest, redacted)
					continue
				}
				if sensitiveFlag.MatchString(flag) {
					t[i] = flag
					redactValues = true
					firstValue = true
					continue
				}
			}
			t[i] = redact(t[i])
		}
	case string:
		return redactString(t)
	}
	return v
}

func cutPrefixAny(s string, prefixes ...string) (string, bool) {
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(s, p); ok {
			return rest, true
		}
	}
	return "", false
}

// pairName is the name of an environment-style {name|key, value} pair.
func pairName(m map[string]any) (string, bool) {
	if _, ok := m["value"]; !ok {
		return "", false
	}
	for _, k := range []string{"name", "key"} {
		if s, ok := m[k].(string); ok {
			return s, true
		}
	}
	return "", false
}

func redactEnvAssignment(s, placeholder string) string {
	key, val, ok := strings.Cut(s, "=")
	if !ok {
		return redactStringWith(s, placeholder)
	}
	if sensitiveKey.MatchString(strings.TrimSpace(key)) {
		return key + "=" + placeholder
	}
	return key + "=" + redactStringWith(val, placeholder)
}

func redactHeaderValue(s, placeholder string) string {
	name, val, ok := strings.Cut(s, ":")
	if !ok {
		return redactStringWith(s, placeholder)
	}
	if sensitiveKey.MatchString(strings.TrimSpace(name)) {
		if strings.HasPrefix(val, " ") {
			return name + ": " + placeholder
		}
		return name + ":" + placeholder
	}
	return name + ":" + redactStringWith(val, placeholder)
}

func redactString(s string) string {
	return redactStringWith(s, redacted)
}

func redactStringWith(s, placeholder string) string {
	if s == "" {
		return s
	}
	s = redactInlineEnvAndHeader(s)
	s = redactInlineFlags(s)
	s = inlineAssign.ReplaceAllStringFunc(s, func(m string) string {
		key, val, _ := strings.Cut(m, "=")
		name := strings.ToLower(strings.TrimLeft(key, " \t\n\r,;'\""))
		if (strings.HasSuffix(name, "_tokens") || name == "tokens") && numeric.MatchString(val) {
			return m
		}
		if val == redacted || val == commandlog.Redacted {
			return m
		}
		return key + "=" + commandlog.Redacted
	})
	s = commandlog.Redact(s)
	if placeholder != commandlog.Redacted {
		s = strings.ReplaceAll(s, commandlog.Redacted, placeholder)
	}
	return s
}

func redactInlineEnvAndHeader(s string) string {
	return inlineEnvHeader.ReplaceAllStringFunc(s, func(m string) string {
		parts := inlineEnvHeader.FindStringSubmatch(m)
		lead, flag, sep, raw := parts[1], parts[2], parts[3], parts[4]
		quoted := byte(0)
		inner := raw
		if len(raw) >= 2 && (raw[0] == '"' || raw[0] == '\'') && raw[len(raw)-1] == raw[0] {
			quoted = raw[0]
			inner = raw[1 : len(raw)-1]
		}
		var out string
		if flag == "-e" || flag == "--env" {
			out = redactEnvAssignment(inner, commandlog.Redacted)
		} else {
			out = redactHeaderValue(inner, commandlog.Redacted)
		}
		if quoted != 0 {
			out = string(quoted) + out + string(quoted)
		}
		return lead + flag + sep + out
	})
}

func isFlagBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v', '"', '\'', '(', '[', '{', ',', ';':
		return true
	default:
		return false
	}
}

func redactInlineFlags(s string) string {
	var b strings.Builder
	cursor := 0
	for cursor < len(s) {
		loc := inlineFlag.FindStringSubmatchIndex(s[cursor:])
		if loc == nil {
			if cursor == 0 {
				return s
			}
			b.WriteString(s[cursor:])
			break
		}
		matchStart := cursor + loc[0]
		leadEnd := cursor + loc[3]
		flagStart, flagEnd := cursor+loc[4], cursor+loc[5]
		sepStart, sepEnd := cursor+loc[6], cursor+loc[7]
		valStart, valEnd := cursor+loc[8], cursor+loc[9]
		sep := s[sepStart:sepEnd]
		val := s[valStart:valEnd]

		if leadEnd == matchStart && matchStart > 0 && !isFlagBoundary(s[matchStart-1]) {
			b.WriteString(s[cursor:flagEnd])
			cursor = flagEnd
			continue
		}

		b.WriteString(s[cursor:flagStart])
		if sep != "=" && strings.HasPrefix(val, "--") {
			b.WriteString(s[flagStart:sepEnd])
			cursor = valStart
			continue
		}
		b.WriteString(s[flagStart:flagEnd])
		b.WriteString(sep)
		b.WriteString(commandlog.Redacted)
		cursor = valEnd
		if sep == "=" {
			continue
		}
		// A flag separated by whitespace may take several values (vLLM reads
		// --api-key KEY1 KEY2), so keep redacting until the next flag or delimiter.
		for cursor < len(s) {
			next := inlineFlagNext.FindStringSubmatchIndex(s[cursor:])
			if next == nil {
				break
			}
			nextVal := s[cursor+next[4] : cursor+next[5]]
			if strings.HasPrefix(nextVal, "-") {
				break
			}
			b.WriteString(s[cursor+next[2] : cursor+next[3]])
			b.WriteString(commandlog.Redacted)
			cursor += next[1]
		}
	}
	return b.String()
}
