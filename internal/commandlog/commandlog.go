// Package commandlog provides consistent, credential-safe logging around
// external commands. Callers should create one Execution immediately before
// invoking the command and finish it exactly once with the captured output.
package commandlog

import (
	"encoding/base64"
	"log/slog"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const maxOutputTailBytes = 2048

var (
	// Any prefix before the credential's name counts, as sensitiveName reads
	// an argv: --hf-token, --admin-api-key, and -password are credentials too.
	// A leading boundary prevents mid-word hyphenated English ("multi-token",
	// "per-token") from matching single-dash flags.
	sensitiveFlag = regexp.MustCompile(`(?i)(^|[\s"'(\[{,;])(--?(?:[a-z0-9]+[-_.])*(?:token|password|passwd|passphrase|secret|api[-_]?key|access[-_]?key(?:[-_]id)?|private[-_]?key(?:[-_]pem)?|secret[-_]?key|ssh[-_]?key(?:[-_](?:pem|value|val|data|content|contents|material|body|raw|secret|blob|b64|base64|encoded|text|str|string))?|credentials?|authorization|auth))(=|[ \t]+)(<redacted>|'[^'\n]*'|"[^"\n]*"|[^\s;&|()<>'"]+)`)
	// unprefixedFlagName matches only bare credential flag names (--api-key,
	// not --hf-token), used by RedactOwnScript/RedactOwnArgv to keep shell
	// variable references such as --hf-token "$HF_TOKEN" intact.
	unprefixedFlagName = regexp.MustCompile(`(?i)^--?(?:token|password|passwd|passphrase|secret|api[-_]?key|access[-_]?key(?:[-_]id)?|private[-_]?key(?:[-_]pem)?|secret[-_]?key|ssh[-_]?key|credentials?|authorization|auth)$`)
	bareShellVar       = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\})$`)
	flagNextValue      = regexp.MustCompile(`^([ \t]+)(<redacted>|'[^'\n]*'|"[^"\n]*"|[^\s;&|()<>'"]+)`)
	sensitiveEnv       = regexp.MustCompile(`(?i)(\b[A-Z0-9_]*(?:TOKEN|PASSWORD|PASSWD|PASSPHRASE|SECRET|API_?KEY|ACCESS_?KEY(?:_ID)?|PRIVATE_?KEY(?:_PEM)?|SECRET_?KEY|SSH_?KEY(?:_(?:PEM|VALUE|VAL|DATA|CONTENT|CONTENTS|MATERIAL|BODY|RAW|SECRET|BLOB|B64|BASE64|ENCODED|TEXT|STR|STRING))?|CREDENTIALS?|AUTHORIZATION)=)(?:(?:bearer|basic)[ \t]+[^\s;&|()<>'"]+|'[^']*'|"[^"]*"|[^\s;&|()<>'"]+)`)
	sensitiveURL       = regexp.MustCompile(`(?i)([?&#](?:[a-z0-9]+[-_])*(?:token|password|passwd|passphrase|secret|api[-_]?key|access[-_]?key(?:[-_]id)?|private[-_]?key(?:[-_]pem)?|secret[-_]?key|ssh[-_]?key|credentials?|authorization|auth)=)[^&#\s'"]+`)
	urlUserinfo        = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/@\s]+@`)
	authHeader         = regexp.MustCompile(`(?i)((?:proxy[-_])?authorization\s*:\s*(?:bearer|basic)[ \t]+)[^\s'"&,;)}\]]+`)
	standaloneBearer   = regexp.MustCompile(`(?i)\b(bearer)([ \t]+)([^\s'"&,;)}\]]+)`)
	standaloneBasic    = regexp.MustCompile(`(?i)\b(basic)([ \t]+)([^\s'"&,;)}\]]+)`)
	jsonKey            = regexp.MustCompile(`"([^"\n]{1,64})"\s*:`)
	// A program that prints its own configuration writes a credential as a
	// quoted key and its value (a Python dict, JSON) or as name=value with the
	// value a list or a quoted string (an argparse Namespace). The key is
	// captured so only a name that is a credential's (sensitiveName) is
	// redacted: "max_tokens" keeps its value. Only a quoted or list value is
	// taken, so prose that merely names a key is left as it is.
	quotedKeyValue = regexp.MustCompile(`((?:'([^'\n]{1,64})'|"([^"\n]{1,64})")\s*:\s*)(\[[^\]\n]*\]|'[^'\n]*'|"[^"\n]*")`)
	namedListValue = regexp.MustCompile(`(\b([A-Za-z][A-Za-z0-9_.-]{0,63})=)(\[[^\]\n]*\]|'[^'\n]*'|"[^"\n]*")`)
	// Tokens recognisable by their own shape wherever they appear.
	knownTokenShape  = regexp.MustCompile(`\b(?:hf_[A-Za-z0-9]{20,}|sk-[A-Za-z0-9_-]{16,}|gwp_[A-Za-z0-9_-]+)`)
	privateKeyHeader = regexp.MustCompile(`(?i)BEGIN\s+(?:[A-Z0-9-]+\s+)?PRIVATE\s+KEY\b`)
	scriptSecret     = regexp.MustCompile(`(?im)(?:^|[;\s])(?:export\s+)?[A-Z0-9_]*(?:TOKEN|PASSWORD|PASSWD|PASSPHRASE|SECRET|API_?KEY|ACCESS_?KEY(?:_ID)?|PRIVATE_?KEY(?:_PEM)?|SECRET_?KEY|SSH_?KEY(?:_(?:PEM|VALUE|VAL|DATA|CONTENT|CONTENTS|MATERIAL|BODY|RAW|SECRET|BLOB|B64|BASE64|ENCODED|TEXT|STR|STRING))?|CREDENTIALS?|AUTHORIZATION)\s*=`)
)

// bearerProseWords are ordinary English words that follow "bearer" in error
// messages and documentation ("bearer token required", "bearer auth") rather
// than an actual credential value.
var bearerProseWords = map[string]bool{
	"token": true, "tokens": true, "auth": true, "authentication": true,
	"authorization": true, "scheme": true, "header": true, "headers": true,
	"credential": true, "credentials": true, "mode": true, "format": true,
	"type": true, "string": true, "value": true, "prefix": true, "flow": true,
	"grant": true, "access": true, "only": true, "based": true,
	"is": true, "are": true, "was": true, "for": true, "of": true, "in": true,
	"to": true, "and": true, "or": true, "the": true, "a": true, "an": true,
	"not": true, "required": true, "missing": true, "invalid": true,
	"expired": true, "expected": true,
}

const redactedValue = Redacted

// Redacted is what a secret is replaced with in a logged command.
const Redacted = "<redacted>"

type Execution struct {
	command string
	started time.Time
	once    sync.Once
}

func Start(command string) *Execution {
	execution := &Execution{command: Redact(command), started: time.Now()}
	slog.Info("external command started", "command", execution.command)
	return execution
}

func (e *Execution) Finish(output string, err error) {
	e.once.Do(func() {
		attrs := []any{
			"command", e.command,
			"duration", time.Since(e.started).String(),
			"output_bytes", len(output),
		}
		if err != nil {
			attrs = append(attrs, "err", err, "output_tail", outputTail(output))
			slog.Warn("external command failed", attrs...)
			return
		}
		slog.Info("external command finished", attrs...)
	})
}

func Redact(command string) string { return redactText(command, false) }

func redactText(command string, keepPrefixedVarRef bool) string {
	if plainWord(command) {
		return command
	}
	command = redactNamed(quotedKeyValue, command)
	command = redactNamed(namedListValue, command)
	command = redactFlagValues(command, sensitiveFlag, keepPrefixedVarRef)
	command = knownTokenShape.ReplaceAllString(command, redactedValue)
	command = sensitiveEnv.ReplaceAllStringFunc(command, func(match string) string {
		name, value, _ := strings.Cut(match, "=")
		if strings.HasPrefix(value, redactedValue) {
			return match // already redacted as a list or quoted value above
		}
		return name + "=" + redactedValue
	})
	command = sensitiveURL.ReplaceAllString(command, `${1}<redacted>`)
	command = urlUserinfo.ReplaceAllString(command, `${1}<redacted>@`)
	command = authHeader.ReplaceAllString(command, `${1}<redacted>`)
	return redactBearerAndBasic(command)
}

func redactBearerAndBasic(text string) string {
	text = standaloneBearer.ReplaceAllStringFunc(text, func(match string) string {
		parts := standaloneBearer.FindStringSubmatch(match)
		if isRedactedToken(parts[3]) || isBearerProseWord(parts[3]) {
			return match
		}
		return parts[1] + parts[2] + redactedValue
	})
	return standaloneBasic.ReplaceAllStringFunc(text, func(match string) string {
		parts := standaloneBasic.FindStringSubmatch(match)
		if isRedactedToken(parts[3]) || !looksLikeBasicCredential(parts[3]) {
			return match
		}
		return parts[1] + parts[2] + redactedValue
	})
}

func isRedactedToken(val string) bool {
	return val == redactedValue || val == "[redacted]" || val == "[REDACTED]"
}

func isBearerProseWord(val string) bool {
	cleaned := strings.ToLower(strings.TrimRight(val, ".:;,?!"))
	return bearerProseWords[cleaned]
}

// looksLikeBasicCredential reports whether val resembles a Base64-encoded
// HTTP Basic credential (e.g. "dXNlcjpwYXNz", "YTpi") rather than an English
// word ("configuration", "mode", "auth") or a plain number.
func looksLikeBasicCredential(val string) bool {
	if len(val) < 4 {
		return false
	}
	hasUpper, hasLower, hasDigit, hasSymbol, internalUpper := false, false, false, false, false
	for i := 0; i < len(val); i++ {
		c := val[i]
		switch {
		case c >= 'A' && c <= 'Z':
			hasUpper = true
			if i > 0 {
				internalUpper = true
			}
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '+' || c == '/' || c == '=' || c == '_' || c == '-':
			hasSymbol = true
		default:
			return false
		}
	}
	// Plain English words (all lower, Title-Case, all upper) and plain numbers
	// are prose, not Base64 credentials.
	if !hasDigit && !hasSymbol && !(hasLower && internalUpper) {
		return false
	}
	if !hasUpper && !hasLower && !hasSymbol {
		return false // pure digits
	}
	if len(val) >= 8 {
		return true
	}
	// Short 4-7 char Base64 strings count when they decode to "user:pass".
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(val); err == nil && strings.ContainsRune(string(decoded), ':') {
			return true
		}
	}
	return false
}

func isFlagBoundaryByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\f', '\v', '"', '\'', '(', '[', '{', ',', ';':
		return true
	default:
		return false
	}
}

func isShellVarRef(val string) bool {
	return bareShellVar.MatchString(strings.Trim(val, `'"`))
}

// redactFlagValues replaces every value of a credential flag in command text.
// A "=" binds one value; horizontal whitespace may introduce several values
// (vLLM reads --api-key KEY1 KEY2) up to the next flag or shell delimiter.
// When keepPrefixedVarRef is set, a prefixed flag (e.g. --hf-token "$HF_TOKEN")
// keeps shell variable references as written while still redacting literal
// secret values.
func redactFlagValues(command string, flag *regexp.Regexp, keepPrefixedVarRef bool) string {
	var b strings.Builder
	cursor := 0
	for cursor < len(command) {
		loc := flag.FindStringSubmatchIndex(command[cursor:])
		if loc == nil {
			if cursor == 0 {
				return command
			}
			b.WriteString(command[cursor:])
			break
		}
		matchStart := cursor + loc[0]
		leadEnd := cursor + loc[3]
		flagStart, flagEnd := cursor+loc[4], cursor+loc[5]
		sepStart, sepEnd := cursor+loc[6], cursor+loc[7]
		valStart, valEnd := cursor+loc[8], cursor+loc[9]
		if leadEnd == matchStart && matchStart > 0 && !isFlagBoundaryByte(command[matchStart-1]) {
			b.WriteString(command[cursor:flagEnd])
			cursor = flagEnd
			continue
		}
		flagName := command[flagStart:flagEnd]
		sep := command[sepStart:sepEnd]
		val := command[valStart:valEnd]
		keepRef := keepPrefixedVarRef && !unprefixedFlagName.MatchString(flagName)

		b.WriteString(command[cursor:flagStart])
		if sep != "=" && strings.HasPrefix(val, "--") {
			b.WriteString(command[flagStart:sepEnd])
			cursor = valStart
			continue
		}
		b.WriteString(flagName)
		b.WriteString(sep)
		if keepRef && isShellVarRef(val) {
			b.WriteString(val)
		} else {
			b.WriteString(redactedValue)
		}
		cursor = valEnd
		if sep == "=" {
			continue
		}
		for cursor < len(command) {
			next := flagNextValue.FindStringSubmatchIndex(command[cursor:])
			if next == nil {
				break
			}
			nextVal := command[cursor+next[4] : cursor+next[5]]
			if strings.HasPrefix(nextVal, "-") {
				break
			}
			b.WriteString(command[cursor+next[2] : cursor+next[3]])
			if keepRef && isShellVarRef(nextVal) {
				b.WriteString(nextVal)
			} else {
				b.WriteString(redactedValue)
			}
			cursor += next[1]
		}
	}
	return b.String()
}

// forEachFlagValue calls fn with every value of a credential flag in text,
// using the same flag-and-continuation boundaries as redactFlagValues.
func forEachFlagValue(text string, flag *regexp.Regexp, fn func(string)) {
	for cursor := 0; cursor < len(text); {
		loc := flag.FindStringSubmatchIndex(text[cursor:])
		if loc == nil {
			return
		}
		matchStart := cursor + loc[0]
		leadEnd := cursor + loc[3]
		flagEnd := cursor + loc[5]
		if leadEnd == matchStart && matchStart > 0 && !isFlagBoundaryByte(text[matchStart-1]) {
			cursor = flagEnd
			continue
		}
		sep := text[cursor+loc[6] : cursor+loc[7]]
		valStart, valEnd := cursor+loc[8], cursor+loc[9]
		val := text[valStart:valEnd]
		if sep != "=" && strings.HasPrefix(val, "--") {
			cursor = valStart
			continue
		}
		fn(val)
		cursor = valEnd
		if sep == "=" {
			continue
		}
		for cursor < len(text) {
			next := flagNextValue.FindStringSubmatchIndex(text[cursor:])
			if next == nil {
				break
			}
			nextVal := text[cursor+next[4] : cursor+next[5]]
			if strings.HasPrefix(nextVal, "-") {
				break
			}
			fn(nextVal)
			cursor += next[1]
		}
	}
}

// plainWord reports whether no pattern of this package can match text: each
// needs an "=", a ":" or a blank, or a token recognisable by its own shape.
// Most words of a launch command (a flag, a number, a path) are plain, and an
// instance list redacts thousands of commands in one request.
func plainWord(text string) bool {
	return !strings.ContainsAny(text, "=: \t\n\f\r") && !strings.Contains(text, "hf_") && !strings.Contains(text, "sk-") && !strings.Contains(text, "gwp_")
}

// redactNamed replaces the value of every "name value" pair pattern finds
// whose name is a credential's. The pattern's first group is everything up to
// the value; the name is its first non-empty group after that.
func redactNamed(pattern *regexp.Regexp, text string) string {
	return pattern.ReplaceAllStringFunc(text, func(match string) string {
		groups := pattern.FindStringSubmatch(match)
		name := ""
		for _, group := range groups[2 : len(groups)-1] {
			if group != "" {
				name = group
				break
			}
		}
		if !sensitiveName(name) {
			return match
		}
		return groups[1] + redactedValue
	})
}

// RedactArgv removes credentials without flattening argv into a command line.
// Keeping the slice shape intact matters to launch observation: callers must
// be able to distinguish executable and argument boundaries after redaction.
func RedactArgv(argv []string) []string { return redactArgv(argv, false) }

func redactArgv(argv []string, keepPrefixedVarRef bool) []string {
	if argv == nil {
		return nil
	}
	out := make([]string, len(argv))
	redactNext := false
	redactScriptNext := false
	for i, token := range argv {
		if redactNext {
			if !strings.HasPrefix(token, "--") {
				out[i] = redactedValue
				redactNext = false
				continue
			}
			redactNext = false
		}
		if redactScriptNext {
			out[i] = redactScript(token, keepPrefixedVarRef)
			redactScriptNext = false
			continue
		}
		// udocker/docker state a variable as --env=K=V or -e=K=V; the key is
		// what follows the prefix, and a credential's value is redacted whole,
		// spaces included.
		if prefix, assignment, ok := cutEnvFlagPrefix(token); ok {
			if key, _, ok := strings.Cut(assignment, "="); ok && sensitiveName(key) {
				out[i] = prefix + key + "=" + redactedValue
				continue
			}
		}
		if key, _, ok := strings.Cut(token, "="); ok && sensitiveName(strings.TrimLeft(key, "-")) {
			if strings.ContainsAny(key, shellSyntax) {
				// A script or command line that is one word: what stands before
				// the first "=" may hold a secret of its own.
				out[i] = redactScript(token, keepPrefixedVarRef)
				continue
			}
			out[i] = key + "=" + redactedValue
			continue
		}
		trimmed := strings.TrimSpace(token)
		if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && hasJSONSecretKey(trimmed) {
			out[i] = redactedValue
			continue
		}
		out[i] = redactText(token, keepPrefixedVarRef)
		if strings.HasPrefix(token, "-") && sensitiveName(strings.TrimLeft(token, "-")) {
			redactNext = true
		}
		if token == "-c" && i > 0 && isShellExecutable(argv[i-1]) {
			redactScriptNext = true
		}
	}
	return out
}

// RedactLaunchArgv is RedactArgv for the argv of a launch. A flag may take
// several values (vLLM reads --api-key KEY KEY), so every word up to the next
// flag is the secret's.
func RedactLaunchArgv(argv []string) []string { return redactLaunchArgv(argv, false) }

func redactLaunchArgv(argv []string, keepPrefixedVarRef bool) []string {
	out := redactArgv(argv, keepPrefixedVarRef)
	for i := 0; i+1 < len(argv); i++ {
		if !strings.HasPrefix(argv[i], "-") || strings.Contains(argv[i], "=") || !sensitiveName(strings.TrimLeft(argv[i], "-")) || out[i+1] != redactedValue {
			continue
		}
		for i += 2; i < len(argv) && !strings.HasPrefix(argv[i], "-"); i++ {
			out[i] = redactedValue
		}
		i-- // the next flag, read by the loop
	}
	return out
}

// RedactOwnScript and RedactOwnArgv redact a command for a reader who may
// read its secrets, and who saves the result as a command to run again (the
// template export): bare credential flags (--api-key) and literal values of
// prefixed credential flags (--hf-token hf_secret) are always redacted, while
// shell variable references on prefixed flags (--hf-token "$HF_TOKEN") stay as
// written.
func RedactOwnScript(script string) string { return redactScript(script, true) }

// RedactOwnArgv is RedactOwnScript for an argv, including multi-value flags.
func RedactOwnArgv(argv []string) []string { return redactLaunchArgv(argv, true) }

// RedactEnv preserves environment key presence while removing sensitive
// values. The returned map never aliases the input.
func RedactEnv(env map[string]string) map[string]string {
	if env == nil {
		return nil
	}
	out := make(map[string]string, len(env))
	for key, value := range env {
		if sensitiveName(key) {
			out[key] = redactedValue
			continue
		}
		out[key] = redactStructuredValue(value)
	}
	return out
}

// RedactScript applies text redaction before a script is logged, persisted, or
// returned through an API. Structured argv/env should use their own helpers.
func RedactScript(script string) string { return redactScript(script, false) }

func redactScript(script string, keepPrefixedVarRef bool) string {
	if plainWord(script) {
		return script
	}
	// Shell syntax is too broad to safely preserve around a secret assignment:
	// quoted values may span lines, use heredocs, or expand indirectly. Once a
	// sensitive assignment or private-key block is present, redact the script as
	// one value instead of pretending partial regex replacement is complete.
	if scriptSecret.MatchString(script) || hasJSONSecretKey(script) || privateKeyHeader.MatchString(script) {
		return redactedValue
	}
	return redactText(script, keepPrefixedVarRef)
}

// RedactStructured clones JSON-shaped data while removing secrets at every
// depth. It is intended for API projections of arbitrary maps and slices where
// neither the producer nor the reader can assume a fixed schema.
func RedactStructured(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if sensitiveName(key) {
				out[key] = redactedValue
				continue
			}
			out[key] = RedactStructured(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, child := range typed {
			out[index] = RedactStructured(child)
		}
		return out
	case string:
		return RedactScript(typed)
	default:
		return value
	}
}

func redactStructuredValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && hasJSONSecretKey(trimmed) {
		return redactedValue
	}
	return Redact(value)
}

func hasJSONSecretKey(text string) bool {
	for _, match := range jsonKey.FindAllStringSubmatch(text, -1) {
		if sensitiveName(match[1]) {
			return true
		}
	}
	return false
}

func isShellExecutable(value string) bool {
	switch strings.ToLower(filepath.Base(strings.TrimSpace(value))) {
	case "sh", "bash", "zsh", "dash", "ash", "ksh":
		return true
	default:
		return false
	}
}

func cutEnvFlagPrefix(token string) (string, string, bool) {
	if rest, ok := strings.CutPrefix(token, "--env="); ok {
		return "--env=", rest, true
	}
	if rest, ok := strings.CutPrefix(token, "-e="); ok {
		return "-e=", rest, true
	}
	return "", "", false
}

// nameSeparators writes the separators of a credential's name one way.
var nameSeparators = strings.NewReplacer("-", "_", ".", "_")

func sensitiveName(name string) bool {
	normalized := strings.ToLower(nameSeparators.Replace(strings.TrimSpace(name)))
	switch normalized {
	case "token", "password", "passwd", "passphrase", "secret",
		"api_key", "apikey", "access_key", "accesskey", "access_key_id",
		"private_key", "privatekey", "private_key_pem",
		"secret_key", "secretkey", "ssh_key", "sshkey", "ssh_key_pem",
		"credential", "credentials", "authorization":
		return true
	}
	for _, suffix := range []string{
		"_token", "_password", "_passwd", "_passphrase", "_secret",
		"_api_key", "_apikey", "_access_key", "_accesskey", "_access_key_id",
		"_private_key", "_privatekey", "_private_key_pem",
		"_secret_key", "_secretkey", "_ssh_key", "_sshkey", "_ssh_key_pem",
		"_credential", "_credentials", "_authorization",
	} {
		if strings.HasSuffix(normalized, suffix) {
			return true
		}
	}
	for _, stem := range []string{"private_key_", "ssh_key_", "secret_key_", "api_key_"} {
		idx := strings.Index(normalized, stem)
		if idx < 0 || (idx > 0 && normalized[idx-1] != '_') {
			continue
		}
		switch normalized[idx+len(stem):] {
		case "pem", "value", "val", "data", "content", "contents", "material", "body", "raw", "secret", "blob", "b64", "base64", "encoded", "text", "str", "string":
			return true
		}
	}
	return false
}

func outputTail(output string) string {
	output = strings.TrimSpace(output)
	if len(output) <= maxOutputTailBytes {
		return output
	}
	return "..." + output[len(output)-maxOutputTailBytes:]
}
