package appspec

import (
	"regexp"
	"strings"
)

// Platform variables: the GPUWORKS_* names a compose file may interpolate.
// Every reference carries a default (${GPUWORKS_WEB_PORT:-8080}), which is
// what plain `docker compose up` uses; the platform substitutes its own
// value.
const (
	VarWebPort      = "GPUWORKS_WEB_PORT"
	VarWebHost      = "GPUWORKS_WEB_HOST"
	VarBasePath     = "GPUWORKS_BASE_PATH"
	VarGatewayPort  = "GPUWORKS_GATEWAY_PORT"
	VarGatewayURL   = "GPUWORKS_GATEWAY_URL"
	VarGatewayKey   = "GPUWORKS_GATEWAY_KEY"
	VarAppData      = "GPUWORKS_APP_DATA"
	VarInstanceData = "GPUWORKS_INSTANCE_DATA"
	// VarIdentitySecret is the key the platform signs the X-GPUWorks-Identity
	// header with for this instance (docs/reference/app-format.md). Empty
	// outside the platform: an app without it trusts no identity header.
	VarIdentitySecret = "GPUWORKS_IDENTITY_SECRET"
	// VarAppsURL is where the service calls other apps through the
	// platform, and VarAppsToken what it authenticates with (x-gpuworks.calls).
	// Empty outside the platform: there is nobody to call.
	VarAppsURL   = "GPUWORKS_APPS_URL"
	VarAppsToken = "GPUWORKS_APPS_TOKEN"
	// VarPlatformURL is where the service reaches the platform API for its
	// own instance, and VarPlatformToken what it authenticates with
	// (x-gpuworks.platform). Empty outside the platform.
	VarPlatformURL   = "GPUWORKS_PLATFORM_URL"
	VarPlatformToken = "GPUWORKS_PLATFORM_TOKEN"
	// VarConsoleURL is the console's external base URL as the server knows
	// it (the address the node's agent was installed to reach), for links
	// to console pages. Empty when the server knows none, and outside the
	// platform; any service may use it.
	VarConsoleURL = "GPUWORKS_CONSOLE_URL"
)

// PlatformVariables lists the platform variables in a stable order.
var PlatformVariables = []string{
	VarWebPort, VarWebHost, VarBasePath,
	VarGatewayPort, VarGatewayURL, VarGatewayKey,
	VarAppData, VarInstanceData, VarIdentitySecret,
	VarAppsURL, VarAppsToken,
	VarPlatformURL, VarPlatformToken,
	VarConsoleURL,
}

// optionalPlatformValue reports whether a platform variable may resolve to
// "" on the platform: the console's URL is unknown to some servers.
func optionalPlatformValue(name string) bool { return name == VarConsoleURL }

// PlatformPrefix starts every platform variable; no other name may use it.
const PlatformPrefix = "GPUWORKS_"

func isPlatformVariable(name string) bool {
	for _, v := range PlatformVariables {
		if v == name {
			return true
		}
	}
	return false
}

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// segment is one piece of an interpolated string: literal text ($$ already
// read as $) or a variable reference.
type segment struct {
	text       string
	name       string // set for a variable
	hasDefault bool
	def        string
}

// lexError is why a string does not interpolate: a problem code and the text
// it refers to.
type lexError struct {
	code    string
	param   string // "at" or "form"
	text    string
	message string
}

// lexInterpolation reads s as compose interpolates it, accepting only
// ${NAME}, ${NAME:-default} and $$. Compose's other forms ($NAME,
// ${NAME-default}, ${NAME:?err}, ${NAME:+alt} …) are refused: they behave
// differently between a set-but-empty and an unset variable, or fail the
// file, so the same file would not run the same with and without the
// platform. A default is literal text; a "$" inside one is refused.
func lexInterpolation(s string) ([]segment, *lexError) {
	var out []segment
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out = append(out, segment{text: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			lit.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			return nil, &lexError{CodeInterpolationInvalid, "at", s[i:], `a lone "$" ends the value; write "$$" for a literal $`}
		}
		switch next := s[i+1]; {
		case next == '$':
			lit.WriteByte('$')
			i++
		case next == '{':
			end := strings.IndexByte(s[i+2:], '}')
			if end < 0 {
				return nil, &lexError{CodeInterpolationInvalid, "at", s[i:], "${ is not closed"}
			}
			body := s[i+2 : i+2+end]
			seg, ok := readReference(body)
			if !ok {
				return nil, &lexError{CodeInterpolationUnsupported, "form", "${" + body + "}",
					"only ${NAME} and ${NAME:-default} are supported (a default holds no $)"}
			}
			flush()
			out = append(out, seg)
			i += 2 + end
		case next == '_' || next >= 'A' && next <= 'Z' || next >= 'a' && next <= 'z':
			j := i + 1
			for j < len(s) && (s[j] == '_' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= '0' && s[j] <= '9') {
				j++
			}
			return nil, &lexError{CodeInterpolationUnsupported, "form", s[i:j],
				`write variables as ${NAME}, not $NAME; "$$" is a literal $`}
		default:
			return nil, &lexError{CodeInterpolationInvalid, "at", s[i:], `"$" must start ${NAME} or be doubled ("$$") for a literal $`}
		}
	}
	flush()
	return out, nil
}

// readReference reads the inside of ${...}: NAME or NAME:-default.
func readReference(body string) (segment, bool) {
	name, def, hasDefault := strings.Cut(body, ":-")
	if !envNameRE.MatchString(name) || strings.Contains(def, "$") {
		return segment{}, false
	}
	return segment{name: name, hasDefault: hasDefault, def: def}, true
}

// template writes a segment back as a template: $ doubled in text, a
// variable as ${NAME} or ${NAME:-default}.
func (seg segment) template() string {
	if seg.name == "" {
		return strings.ReplaceAll(seg.text, "$", "$$")
	}
	if seg.hasDefault {
		return "${" + seg.name + ":-" + seg.def + "}"
	}
	return "${" + seg.name + "}"
}

// interpolate substitutes values into a template that parsed. value returns
// a variable's value and whether it is set and not empty; an unset or empty
// variable takes the reference's default, as compose's ":-" does.
func interpolate(s string, value func(name string) (string, bool)) string {
	segs, _ := lexInterpolation(s) // validated when the file parsed
	var b strings.Builder
	for _, seg := range segs {
		switch {
		case seg.name == "":
			b.WriteString(seg.text)
		default:
			if v, ok := value(seg.name); ok && v != "" {
				b.WriteString(v)
			} else {
				b.WriteString(seg.def)
			}
		}
	}
	return b.String()
}
