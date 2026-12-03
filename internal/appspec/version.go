package appspec

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// An app's version (x-gpuworks.version) is a Semantic Versioning 2.0.0
// string; what it requires of the platform (x-gpuworks.requires.platform) is
// a constraint on the platform's release number. Both are optional in a file
// an administrator imports by hand; an app index requires the version
// (docs/reference/app-format.md "Versions").

// Downgrade rules (x-gpuworks.data.downgrade): whether an installed version
// that keeps data may be replaced by a lower one.
const (
	DowngradeAllowed = "allowed"
	DowngradeRefused = "refused"
)

var semverRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)` +
	`(?:-((?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?` +
	`(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

// maxVersionLength bounds a version string (the store keeps 64 bytes).
const maxVersionLength = 64

// Version is a parsed Semantic Versioning 2.0.0 version.
type Version struct {
	Major, Minor, Patch uint64
	// Pre are the dot-separated pre-release identifiers; build metadata is
	// dropped, since it does not take part in precedence.
	Pre []string
}

// ParseVersion reads a Semantic Versioning 2.0.0 string ("1.4.0",
// "2.0.0-rc.1", "1.0.0+build.5"); no leading "v".
func ParseVersion(s string) (Version, error) {
	if len(s) > maxVersionLength {
		return Version{}, errors.New("longer than 64 characters")
	}
	m := semverRE.FindStringSubmatch(s)
	if m == nil {
		return Version{}, errors.New("not a semantic version (MAJOR.MINOR.PATCH[-PRERELEASE][+BUILD])")
	}
	var v Version
	var err error
	for i, dst := range []*uint64{&v.Major, &v.Minor, &v.Patch} {
		if *dst, err = strconv.ParseUint(m[i+1], 10, 64); err != nil {
			return Version{}, errors.New("a number is too large")
		}
	}
	if m[4] != "" {
		v.Pre = strings.Split(m[4], ".")
	}
	return v, nil
}

// ValidVersion reports whether s is a Semantic Versioning 2.0.0 version.
func ValidVersion(s string) bool {
	_, err := ParseVersion(s)
	return err == nil
}

// Compare orders v and o by Semantic Versioning precedence: -1, 0 or 1.
func (v Version) Compare(o Version) int {
	for _, pair := range [][2]uint64{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(v.Pre) == 0 && len(o.Pre) == 0:
		return 0
	case len(v.Pre) == 0:
		return 1
	case len(o.Pre) == 0:
		return -1
	}
	for i := 0; i < len(v.Pre) && i < len(o.Pre); i++ {
		if c := comparePre(v.Pre[i], o.Pre[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(v.Pre) < len(o.Pre):
		return -1
	case len(v.Pre) > len(o.Pre):
		return 1
	}
	return 0
}

// comparePre orders two pre-release identifiers: numeric ones numerically
// and below alphanumeric ones, which compare in ASCII order.
func comparePre(a, b string) int {
	na, aNum := numeric(a)
	nb, bNum := numeric(b)
	switch {
	case aNum && bNum:
		switch {
		case na < nb:
			return -1
		case na > nb:
			return 1
		}
		return 0
	case aNum:
		return -1
	case bNum:
		return 1
	}
	return strings.Compare(a, b)
}

func numeric(s string) (uint64, bool) {
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

// CompareVersions orders two version strings: -1, 0 or 1. Either one not a
// valid version is ok false.
func CompareVersions(a, b string) (int, bool) {
	va, err := ParseVersion(a)
	if err != nil {
		return 0, false
	}
	vb, err := ParseVersion(b)
	if err != nil {
		return 0, false
	}
	return va.Compare(vb), true
}

// Release is a platform release number: YEAR.MONTH.PATCH as the platform
// tags its releases (v26.12.0). A requirement written with two numbers
// (26.12) has patch 0.
type Release struct{ Major, Minor, Patch uint64 }

func (r Release) String() string {
	return strconv.FormatUint(r.Major, 10) + "." + strconv.FormatUint(r.Minor, 10) + "." + strconv.FormatUint(r.Patch, 10)
}

func (r Release) compare(o Release) int {
	for _, pair := range [][2]uint64{{r.Major, o.Major}, {r.Minor, o.Minor}, {r.Patch, o.Patch}} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1
			}
			return 1
		}
	}
	return 0
}

var (
	releaseRE         = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(?:\.(0|[1-9][0-9]{0,8}))?$`)
	platformReleaseRE = regexp.MustCompile(`^v?([0-9]{1,9})\.([0-9]{1,9})(?:\.([0-9]{1,9}))?(?:[-+].*)?$`)
)

func parseRelease(m []string) Release {
	var r Release
	r.Major, _ = strconv.ParseUint(m[1], 10, 64)
	r.Minor, _ = strconv.ParseUint(m[2], 10, 64)
	if m[3] != "" {
		r.Patch, _ = strconv.ParseUint(m[3], 10, 64)
	}
	return r
}

// PlatformRelease reads the release number out of the platform's own
// version string (internal/version.Version: "v26.12.0", a build after the
// tag "v26.12.0-5-gabc1234", a release candidate "v26.12.0-rc.1"): the
// leading YEAR.MONTH[.PATCH], whatever follows it. A development build
// ("dev", a bare commit) has no release number: ok false.
func PlatformRelease(version string) (Release, bool) {
	m := platformReleaseRE.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return Release{}, false
	}
	return parseRelease(m), true
}

// Requirement is a constraint on the platform's release number: one or
// more comparisons joined by commas, every one of which must hold
// (">=26.12", ">=26.12.1, <27.0"). The operators are >=, >, <=, < and =.
type Requirement struct {
	clauses []clause
	raw     string
}

type clause struct {
	op      string
	release Release
}

// maxRequirementLength bounds a requirement string.
const maxRequirementLength = 64

// ParseRequirement reads a platform requirement; "" is no requirement.
func ParseRequirement(s string) (Requirement, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Requirement{}, nil
	}
	if len(s) > maxRequirementLength {
		return Requirement{}, errors.New("longer than 64 characters")
	}
	out := Requirement{raw: s}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		op := ""
		for _, candidate := range []string{">=", "<=", ">", "<", "="} {
			if strings.HasPrefix(part, candidate) {
				op = candidate
				break
			}
		}
		if op == "" {
			return Requirement{}, errors.New("each comparison starts with >=, >, <=, < or =")
		}
		m := releaseRE.FindStringSubmatch(strings.TrimSpace(part[len(op):]))
		if m == nil {
			return Requirement{}, errors.New("a release is YEAR.MONTH or YEAR.MONTH.PATCH (26.12, 26.12.1)")
		}
		out.clauses = append(out.clauses, clause{op: op, release: parseRelease(m)})
	}
	return out, nil
}

// String is the requirement as written.
func (r Requirement) String() string { return r.raw }

// Empty reports a requirement that holds for every platform.
func (r Requirement) Empty() bool { return len(r.clauses) == 0 }

// Allows reports whether release satisfies every comparison.
func (r Requirement) Allows(release Release) bool {
	for _, c := range r.clauses {
		cmp := release.compare(c.release)
		var ok bool
		switch c.op {
		case ">=":
			ok = cmp >= 0
		case ">":
			ok = cmp > 0
		case "<=":
			ok = cmp <= 0
		case "<":
			ok = cmp < 0
		case "=":
			ok = cmp == 0
		}
		if !ok {
			return false
		}
	}
	return true
}

// devBuildRE matches what git describe adds to a version built from a commit
// that is not the tag itself ("-5-gabc1234"), or from a dirty tree
// ("-dirty").
var devBuildRE = regexp.MustCompile(`-[0-9]+-g[0-9a-f]{4,40}(?:-dirty)?$|-dirty$`)

// DevelopmentBuild reports whether the platform's version string is a
// development build rather than a release: it has no release number
// ("dev", a bare commit), or it was built after the tag or from a dirty
// tree (git describe's "v26.11.0-3304-g6c159980d", "v26.12.0-dirty"). A
// release tag with a prerelease or build suffix ("v26.12.0-rc.1",
// "v26.11.4+ee") is its release.
func DevelopmentBuild(version string) bool {
	if _, ok := PlatformRelease(version); !ok {
		return true
	}
	return devBuildRE.MatchString(strings.TrimSpace(version))
}

// AllowsPlatform reports whether the platform whose version string is
// version satisfies r. A development build (DevelopmentBuild) satisfies
// every requirement: it is built from source at least as new as its last
// tag, which may predate what an app was written for.
func (r Requirement) AllowsPlatform(version string) bool {
	if DevelopmentBuild(version) {
		return true
	}
	release, _ := PlatformRelease(version)
	return r.Allows(release)
}

// Requires is what an app needs of the platform (x-gpuworks.requires).
type Requires struct {
	// Platform is the constraint on the platform's release, "" for none.
	Platform string
}

// PlatformRequirement is Requires.Platform parsed; a file that linted
// always parses.
func (s *Spec) PlatformRequirement() Requirement {
	r, _ := ParseRequirement(s.Requires.Platform)
	return r
}

// parseVersion reads x-gpuworks.version.
func (p *parser) parseVersion(kv keyValue) string {
	v, ok := p.scalar(kv.value, kv.path)
	if !ok {
		return ""
	}
	if kv.value.Tag != "!!str" {
		p.add(kv.value, kv.path, CodeVersionInvalid, "version "+strconv.Quote(v)+" must be a quoted semantic version (\"1.0.0\")",
			"version", v, "reason", "not a string")
		return ""
	}
	if _, err := ParseVersion(v); err != nil {
		p.add(kv.value, kv.path, CodeVersionInvalid, "version "+strconv.Quote(v)+": "+err.Error(), "version", v, "reason", err.Error())
		return ""
	}
	return v
}

// parseRequires reads x-gpuworks.requires: a mapping whose one key is
// platform.
func (p *parser) parseRequires(kv keyValue) Requires {
	kvs, ok := p.mapping(kv.value, kv.path)
	if !ok {
		return Requires{}
	}
	var out Requires
	for _, f := range kvs {
		switch f.key {
		case "platform":
			raw, ok := p.scalar(f.value, f.path)
			if !ok {
				continue
			}
			if _, err := ParseRequirement(raw); err != nil || strings.TrimSpace(raw) == "" {
				reason := "empty"
				if err != nil {
					reason = err.Error()
				}
				p.add(f.value, f.path, CodeRequiresPlatform, "platform requirement "+strconv.Quote(raw)+": "+reason,
					"requires", raw, "reason", reason)
				continue
			}
			out.Platform = strings.TrimSpace(raw)
		default:
			p.unknownKey(f, "platform")
		}
	}
	return out
}

// parseDowngrade reads x-gpuworks.data.downgrade.
func (p *parser) parseDowngrade(n *yaml.Node, path string) string {
	v, ok := p.scalar(n, path)
	if !ok {
		return ""
	}
	if v != DowngradeAllowed && v != DowngradeRefused {
		p.add(n, path, CodeDataDowngrade, "downgrade "+strconv.Quote(v)+" must be allowed or refused", "downgrade", v)
		return ""
	}
	return v
}

// ValidName reports whether s is an app name (the compose file's name).
func ValidName(s string) bool { return nameRE.MatchString(s) }
