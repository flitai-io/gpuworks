package accounts

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// ownerName validates module namespaces in entry paths (matches single-char
// unit-test owners as well as [a-z][a-z0-9_]{1,31}; API/SyncSources also
// enforce the 2..32 char module grammar).
var (
	ownerName      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	simpleParamSeg = regexp.MustCompile(`^\{[A-Za-z_][A-Za-z0-9_]*\}$`)
)

// registryState is an immutable snapshot of source ownership, offered sign-in
// entries, per-source tenant page scopes, and modules opted into dynamic
// sign-in updates. Readers load it lock-free; writers build a fresh snapshot
// under Registry.mu and swap it atomically.
type registryState struct {
	owner   map[string]string
	entries []Offered
	pages   map[string][]string
	dynamic map[string]bool
}

func emptyRegistryState() *registryState {
	return &registryState{
		owner:   map[string]string{},
		pages:   map[string][]string{},
		dynamic: map[string]bool{},
	}
}

func (r *Registry) loadState() *registryState {
	if s := r.state.Load(); s != nil {
		return s
	}
	return emptyRegistryState()
}

// SignInOutcome is how a sign-in through an identity source ends: a ticket to
// redeem at /api/v1/auth/complete, or a refusal (one of
// messages.SignInRefusals) with its params for the sign-in page. Only this
// package makes one (Accounts.Outcome, Accounts.OutcomeWithoutProvisioning,
// Registry.Refusal), so the ticket, the refusal and its params are always the
// core's (ADR 0135 decision 6); the zero value is SERVICE_UNAVAILABLE. The
// API's sign-in finisher (api.SignInFinisher) turns it into the browser's
// next stop.
type SignInOutcome struct {
	source  string
	ticket  string
	refusal string
	params  map[string]any
	err     error
}

// Source is the identity source the outcome was computed for; "" for the
// zero value and for a refusal of a source its module did not declare.
func (o SignInOutcome) Source() string { return o.source }

// Ticket is the one-time ticket to redeem; "" for a refusal.
func (o SignInOutcome) Ticket() string { return o.ticket }

// Refusal is the code the sign-in page shows: "" with a ticket, and
// SERVICE_UNAVAILABLE for the zero value.
func (o SignInOutcome) Refusal() string {
	if o.ticket == "" && o.refusal == "" {
		return messages.ErrorServiceUnavailable
	}
	return o.refusal
}

// Params are the refusal's params, bounded where the core made them.
func (o SignInOutcome) Params() map[string]any { return o.params }

// Err is what the sign-in answered, for the log.
func (o SignInOutcome) Err() error { return o.err }

// Entry is a sign-in entry an extension offers on the sign-in page: a button
// that sends the browser through the core's /api/v1/auth/sign-in/start to
// Start, one of the extension's AccessPublic GET routes marked SignIn. When
// StartPattern is empty (a static entry), Start is itself the mounted concrete
// route pattern. When StartPattern is set (a dynamic entry), StartPattern is
// the parameterized AccessPublic GET route marked SignIn (such as
// /x/sso/{source}/start) and Start is the concrete path under /x/<owner>/
// matching StartPattern. The routes its identity source calls back are the
// extension's AccessPublic routes marked SignIn too: a platform limit keeps
// them served. Label is shown as is. Icon is reserved: it is passed through
// to the sign-in options, and the console does not show it.
type Entry struct {
	Source       string
	Label        string
	Icon         string
	Start        string
	StartPattern string
}

// Offered is an entry with the extension that offered it.
type Offered struct {
	Entry
	Module string
}

// Offer records owner's sign-in entry. Its source must be one owner declared,
// its label 1-64 characters, and Start a safe concrete path under /x/<owner>;
// a source has at most one entry.
func (r *Registry) Offer(owner string, e Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.loadState()
	if err := r.validateEntry(owner, e, cur.owner); err != nil {
		return err
	}
	for _, prev := range cur.entries {
		if prev.Source == e.Source {
			return fmt.Errorf("extension %s: identity source %s offers a sign-in twice", owner, e.Source)
		}
	}
	nextEntries := append(slices.Clone(cur.entries), Offered{Entry: e, Module: owner})
	r.state.Store(&registryState{owner: cur.owner, entries: nextEntries, pages: cur.pages, dynamic: cur.dynamic})
	return nil
}

// SyncSources atomically replaces owner's owned identity sources, offered
// sign-in entries, and per-source tenant page scopes without touching any
// other extension's state. owner must have opted in via EnableDynamicSignIn
// during Init. A source in tenants narrows that source's entry to those tenant
// slugs (an empty slice puts it on no page); a source absent from tenants
// appears on every tenant's sign-in page.
func (r *Registry) SyncSources(owner string, sources []string, entries []Entry, tenants map[string][]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.loadState()
	if !cur.dynamic[owner] {
		return fmt.Errorf("extension %s: dynamic sign-in is not enabled; call EnableDynamicSignIn during Init", owner)
	}
	if !sourceName.MatchString(owner) {
		return fmt.Errorf("extension %q: invalid module name", owner)
	}
	nextOwner, err := buildOwnerSet(cur.owner, owner, sources)
	if err != nil {
		return err
	}
	nextEntries, err := r.buildEntrySet(cur.entries, nextOwner, owner, entries)
	if err != nil {
		return err
	}
	for src := range tenants {
		if nextOwner[src] != owner {
			return messages.NewProductError(messages.ErrorIdentitySourceConflict,
				fmt.Sprintf("extension %s does not own identity source %s", owner, src), map[string]any{"source": src})
		}
	}
	nextPages := make(map[string][]string, len(cur.pages)+len(tenants))
	for src, slugs := range cur.pages {
		if cur.owner[src] == owner {
			continue
		}
		nextPages[src] = slugs
	}
	for src, slugs := range tenants {
		nextPages[src] = slices.Clone(slugs)
	}
	r.state.Store(&registryState{owner: nextOwner, entries: nextEntries, pages: nextPages, dynamic: cur.dynamic})
	return nil
}

func buildOwnerSet(cur map[string]string, owner string, sources []string) (map[string]string, error) {
	for _, s := range sources {
		if !sourceName.MatchString(s) {
			return nil, fmt.Errorf("extension %s: identity source %q does not match [a-z][a-z0-9_]{1,31}", owner, s)
		}
		if prev, ok := cur[s]; ok && prev != owner {
			return nil, messages.NewProductError(messages.ErrorIdentitySourceConflict,
				fmt.Sprintf("identity source %s belongs to extension %s", s, prev), map[string]any{"source": s})
		}
	}
	nextOwner := make(map[string]string, len(cur)+len(sources))
	for s, prev := range cur {
		if prev != owner {
			nextOwner[s] = prev
		}
	}
	for _, s := range sources {
		nextOwner[s] = owner
	}
	return nextOwner, nil
}

func (r *Registry) buildEntrySet(curEntries []Offered, owners map[string]string, owner string, entries []Entry) ([]Offered, error) {
	seen := make(map[string]bool, len(curEntries)+len(entries))
	nextEntries := make([]Offered, 0, len(curEntries)+len(entries))
	for _, prev := range curEntries {
		if prev.Module == owner {
			continue
		}
		seen[prev.Source] = true
		nextEntries = append(nextEntries, prev)
	}
	for _, e := range entries {
		if err := r.validateEntry(owner, e, owners); err != nil {
			return nil, err
		}
		if seen[e.Source] {
			return nil, fmt.Errorf("extension %s: identity source %s offers a sign-in twice", owner, e.Source)
		}
		seen[e.Source] = true
		nextEntries = append(nextEntries, Offered{Entry: e, Module: owner})
	}
	return nextEntries, nil
}

func (r *Registry) validateEntry(owner string, e Entry, owners map[string]string) error {
	if owners[e.Source] != owner {
		return messages.NewProductError(messages.ErrorIdentitySourceConflict,
			fmt.Sprintf("extension %s did not declare identity source %s", owner, e.Source), map[string]any{"source": e.Source})
	}
	if strings.TrimSpace(e.Label) == "" || utf8.RuneCountInString(e.Label) > 64 {
		return fmt.Errorf("extension %s: sign-in entry %s needs a label of 1-64 characters", owner, e.Source)
	}
	pattern := e.Start
	if e.StartPattern == "" {
		if !ValidSignInStartPath(owner, e.Start, true) {
			return fmt.Errorf("extension %s: sign-in entry %s starts at %q, outside /x/%s or not a clean concrete path", owner, e.Source, e.Start, owner)
		}
	} else {
		if !ValidSignInStartPattern(owner, e.StartPattern, true) {
			return fmt.Errorf("extension %s: sign-in entry %s pattern %q is not a valid route pattern under /x/%s", owner, e.Source, e.StartPattern, owner)
		}
		if !SignInStartMatchesPattern(owner, e.Start, e.StartPattern) {
			return fmt.Errorf("extension %s: sign-in entry %s start %q does not match pattern %q", owner, e.Source, e.Start, e.StartPattern)
		}
		pattern = e.StartPattern
	}
	if check := r.routeCheck.Load(); check != nil && !(*check)(owner, pattern) {
		return fmt.Errorf("extension %s: sign-in entry %s route %q is not one of its AccessPublic GET SignIn routes", owner, e.Source, pattern)
	}
	return nil
}

// ValidSignInStartPath reports whether p is a clean concrete path under
// /x/<module>/ (or /x/<module> when allowRoot is true), rejecting placeholders,
// wildcards, percent-encoding, queries, fragments, backslashes, control chars,
// and non-clean segments.
func ValidSignInStartPath(module, p string, allowRoot bool) bool {
	if !ownerName.MatchString(module) || p == "" || strings.ContainsAny(p, "{}*%?#\\") {
		return false
	}
	if !isCleanPathUnderModule(module, p, allowRoot) {
		return false
	}
	return true
}

// ValidSignInStartPattern reports whether p is a clean route pattern under
// /x/<module>/ (or /x/<module> when allowRoot is true), rejecting wildcards,
// percent-encoding, queries, fragments, backslashes, control chars, and
// allowing only simple parameter placeholder segments {name}.
func ValidSignInStartPattern(module, p string, allowRoot bool) bool {
	if !ownerName.MatchString(module) || p == "" || strings.ContainsAny(p, "*%?#\\") {
		return false
	}
	if !isCleanPathUnderModule(module, p, allowRoot) {
		return false
	}
	for _, seg := range strings.Split(p, "/")[1:] {
		if strings.ContainsAny(seg, "{}") && !simpleParamSeg.MatchString(seg) {
			return false
		}
	}
	return true
}

// SignInStartMatchesPattern validates that start is a clean concrete path
// under module's namespace and, when pattern is non-empty, that pattern is a
// valid route pattern under module's namespace whose segments match start.
func SignInStartMatchesPattern(module, start, pattern string) bool {
	if pattern == "" {
		return ValidSignInStartPath(module, start, true)
	}
	if !ValidSignInStartPattern(module, pattern, true) || !ValidSignInStartPath(module, start, false) {
		return false
	}
	sSegs := strings.Split(start, "/")
	pSegs := strings.Split(pattern, "/")
	if len(sSegs) != len(pSegs) {
		return false
	}
	for i, ps := range pSegs {
		if simpleParamSeg.MatchString(ps) {
			if sSegs[i] == "" {
				return false
			}
			continue
		}
		if sSegs[i] != ps {
			return false
		}
	}
	return true
}

func isCleanPathUnderModule(module, p string, allowRoot bool) bool {
	for i := 0; i < len(p); i++ {
		if p[i] <= 0x20 || p[i] == 0x7f {
			return false
		}
	}
	if path.Clean(p) != p {
		return false
	}
	prefix := "/x/" + module
	return strings.HasPrefix(p, prefix+"/") || (allowRoot && p == prefix)
}

// Entries are the offered entries in the order they were offered.
func (r *Registry) Entries() []Offered { return slices.Clone(r.loadState().entries) }

// Refusal is the outcome of owner refusing a sign-in through source that its
// identity source refused or that did not check out: IDENTITY_SIGN_IN_FAILED
// naming the source and its entry's label (the source's name when it has no
// entry). An extension refuses only for a source it owns: for another's,
// owned is false and the outcome is SERVICE_UNAVAILABLE naming no source,
// without cause, so the refusal is not logged a second time as a failed
// sign-in.
func (r *Registry) Refusal(owner, source string, cause error) (out SignInOutcome, owned bool) {
	cur := r.loadState()
	if cur.owner[source] != owner {
		return SignInOutcome{refusal: messages.ErrorServiceUnavailable}, false
	}
	label := source
	for _, e := range cur.entries {
		if e.Source == source {
			label = e.Label
		}
	}
	return refused(source, label, cause), true
}

// SetSignInTenants puts the entry of owner's source on the sign-in pages of
// the tenants with these slugs only (ADR 0136 decision 4), replacing what an
// earlier call said; the default tenant's slug is /login. Until it is called
// the entry is on every page; with no slug it is on none, for a source people
// reach only from their application's home. The answer is this process's: an
// extension calls it on every cluster member.
//
// A slug is what a page is named by and never changes. Slugs are not checked
// against the tenants: one no tenant has yet matches no page until the tenant
// is created. It narrows where the button is shown, not who may sign in where:
// a sign-in that starts from a link, or is under way, goes on, and its ticket
// decides the tenant.
//
// A source owner does not own is IDENTITY_SOURCE_CONFLICT.
func (r *Registry) SetSignInTenants(owner, source string, slugs ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.loadState()
	if cur.owner[source] != owner {
		return messages.NewProductError(messages.ErrorIdentitySourceConflict,
			fmt.Sprintf("extension %s does not own identity source %s", owner, source), map[string]any{"source": source})
	}
	nextPages := maps.Clone(cur.pages)
	nextPages[source] = slices.Clone(slugs)
	r.state.Store(&registryState{owner: cur.owner, entries: cur.entries, pages: nextPages, dynamic: cur.dynamic})
	return nil
}

// OnPage reports whether source's entry is on the sign-in page of the tenant
// with slug (the default tenant's slug for /login): false when source is no
// longer owned by any module, otherwise on every page until SetSignInTenants
// or SyncSources narrows it.
func (r *Registry) OnPage(source, slug string) bool {
	cur := r.loadState()
	if _, owned := cur.owner[source]; !owned {
		return false
	}
	slugs, narrowed := cur.pages[source]
	return !narrowed || slices.Contains(slugs, slug)
}
