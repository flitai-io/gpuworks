package auth

import "slices"

// ActionRestrictions are the action restrictions in force (ADR 0101
// decisions 5 and 6): what the extensions' rows still allow, per tenant
// and per account, in each namespace (the core's actions, or one
// extension's). Pushed state combines every owner's rows into one value
// and publishes it whole; it is never changed after, so a hook reads it
// with no lock. A nil *ActionRestrictions restricts nothing.
//
// Two precompiled groups are kept (ADR 0101 decision 6): members (with
// default-member fallback rows folded in per owner) and admins (tenant
// hard rows and account rows only, never default-member fallback rows).
// When no effective default-member row is present, both groups share the
// same maps. Each account entry holds the pre-merged sets of every
// namespace constrained in its tenant, so a lookup checks the account
// map first and falls back to the tenant map only when the account has
// no entry at all: at most two map lookups, zero allocations.
type ActionRestrictions struct {
	members restrictionGroup
	admins  restrictionGroup
}

type restrictionGroup struct {
	tenants  map[uint]*restrictedSets
	accounts map[restrictedAccount]*restrictedSets
}

func (g *restrictionGroup) empty() bool {
	return len(g.tenants) == 0 && len(g.accounts) == 0
}

func (g *restrictionGroup) allows(tenant, user uint, a Action) bool {
	if user != 0 {
		if s, ok := g.accounts[restrictedAccount{tenant, user}]; ok {
			return s.allows(a)
		}
	}
	return g.tenants[tenant].allows(a)
}

func (g *restrictionGroup) allowsExtension(tenant, user uint, extension, action string) bool {
	if user != 0 {
		if s, ok := g.accounts[restrictedAccount{tenant, user}]; ok {
			return s.allowsExtension(extension, action)
		}
	}
	return g.tenants[tenant].allowsExtension(extension, action)
}

type restrictedAccount struct{ tenant, user uint }

// restrictedSets are one key's allowed sets: the core's as a bit set by the
// action's ordinal (nil when the key has no core row), an extension's as a
// set of action names (absent when it has no row of that extension).
type restrictedSets struct {
	core       *actionBits
	extensions map[string]map[string]struct{}
}

func (s *restrictedSets) empty() bool {
	return s == nil || (s.core == nil && len(s.extensions) == 0)
}

func (s *restrictedSets) clone() *restrictedSets {
	out := &restrictedSets{}
	if s == nil {
		return out
	}
	if s.core != nil {
		bits := *s.core
		out.core = &bits
	}
	if len(s.extensions) > 0 {
		out.extensions = make(map[string]map[string]struct{}, len(s.extensions))
		for ext, set := range s.extensions {
			cp := make(map[string]struct{}, len(set))
			for name := range set {
				cp[name] = struct{}{}
			}
			out.extensions[ext] = cp
		}
	}
	return out
}

func (s *restrictedSets) intersectCore(bits *actionBits) {
	if bits == nil {
		return
	}
	next := *bits
	if s.core != nil {
		for i := range next {
			next[i] &= s.core[i]
		}
	}
	s.core = &next
}

func (s *restrictedSets) intersectExt(ext string, oset map[string]struct{}) {
	if s.extensions == nil {
		s.extensions = map[string]map[string]struct{}{}
	}
	prev, had := s.extensions[ext]
	next := make(map[string]struct{}, len(oset))
	for name := range oset {
		if !had {
			next[name] = struct{}{}
			continue
		}
		if _, in := prev[name]; in {
			next[name] = struct{}{}
		}
	}
	s.extensions[ext] = next
}

func (s *restrictedSets) intersectWith(other *restrictedSets) {
	if other == nil {
		return
	}
	s.intersectCore(other.core)
	for ext, oset := range other.extensions {
		s.intersectExt(ext, oset)
	}
}

// actionBits is a set of core actions by ordinal; an Action is a uint8.
type actionBits [4]uint64

func (b *actionBits) add(a Action)      { b[a>>6] |= 1 << (a & 63) }
func (b *actionBits) has(a Action) bool { return b[a>>6]&(1<<(a&63)) != 0 }

// RestrictionRow is one row of an owner's restrictions: the actions of
// Extension ("" for the core's) that UserID of TenantID may take. UserID 0
// with DefaultMember false stands for every bound account of the tenant;
// UserID 0 with DefaultMember true stands for a default-member fallback row
// that binds only members for whom Owner pushed no account row in Extension
// (ADR 0101 decision 5). Released marks a pushed account row an
// administrator override released: Owner still pushed an account row in
// Extension (so its default-member fallback row does not step in), while
// the released row itself imposes no restriction.
type RestrictionRow struct {
	Owner         string
	TenantID      uint
	UserID        uint
	DefaultMember bool
	Extension     string
	Allow         []string
	Released      bool
}

type ownerTenantState struct {
	hard          restrictedSets
	defaultMember restrictedSets
	accountRows   map[uint]*restrictedSets
	pushed        map[uint]map[string]bool
}

// NewActionRestrictions compiles rows into the value the hooks read; nil
// when no restriction is in force. Rows with the same Owner ("" for
// single-owner callers) share fallback semantics; across owners every
// owner's contribution is intersected (ADR 0101 decision 5). A core name
// this build does not know allows nothing: leaving it out only narrows.
func NewActionRestrictions(rows []RestrictionRow) *ActionRestrictions {
	if len(rows) == 0 {
		return nil
	}
	byTenant := map[uint]map[string]*ownerTenantState{}
	tenantUsers := map[uint]map[uint]bool{}
	hasDefaultMember := false

	for _, row := range rows {
		if row.UserID > 0 && row.DefaultMember {
			continue
		}
		owners := byTenant[row.TenantID]
		if owners == nil {
			owners = map[string]*ownerTenantState{}
			byTenant[row.TenantID] = owners
		}
		ots := owners[row.Owner]
		if ots == nil {
			ots = &ownerTenantState{}
			owners[row.Owner] = ots
		}
		switch {
		case row.UserID == 0 && !row.DefaultMember:
			if !row.Released {
				ots.hard.restrict(row.Extension, row.Allow)
			}
		case row.UserID == 0 && row.DefaultMember:
			if !row.Released {
				ots.defaultMember.restrict(row.Extension, row.Allow)
				hasDefaultMember = true
			}
		default:
			if ots.pushed == nil {
				ots.pushed = map[uint]map[string]bool{}
			}
			if ots.pushed[row.UserID] == nil {
				ots.pushed[row.UserID] = map[string]bool{}
			}
			ots.pushed[row.UserID][row.Extension] = true
			if tenantUsers[row.TenantID] == nil {
				tenantUsers[row.TenantID] = map[uint]bool{}
			}
			tenantUsers[row.TenantID][row.UserID] = true
			if !row.Released {
				if ots.accountRows == nil {
					ots.accountRows = map[uint]*restrictedSets{}
				}
				acc := ots.accountRows[row.UserID]
				if acc == nil {
					acc = &restrictedSets{}
					ots.accountRows[row.UserID] = acc
				}
				acc.restrict(row.Extension, row.Allow)
			}
		}
	}

	admins := restrictionGroup{
		tenants:  map[uint]*restrictedSets{},
		accounts: map[restrictedAccount]*restrictedSets{},
	}
	for tenant, owners := range byTenant {
		tset := &restrictedSets{}
		for _, ots := range owners {
			tset.intersectWith(&ots.hard)
		}
		if !tset.empty() {
			admins.tenants[tenant] = tset
		}
		for user := range tenantUsers[tenant] {
			hasAcc := false
			for _, ots := range owners {
				if ots.accountRows[user] != nil {
					hasAcc = true
					break
				}
			}
			if !hasAcc {
				continue
			}
			uset := tset.clone()
			for _, ots := range owners {
				uset.intersectWith(ots.accountRows[user])
			}
			if !uset.empty() {
				admins.accounts[restrictedAccount{tenant, user}] = uset
			}
		}
	}

	if !hasDefaultMember {
		if admins.empty() {
			return nil
		}
		return &ActionRestrictions{members: admins, admins: admins}
	}

	members := restrictionGroup{
		tenants:  map[uint]*restrictedSets{},
		accounts: map[restrictedAccount]*restrictedSets{},
	}
	for tenant, owners := range byTenant {
		tset := &restrictedSets{}
		for _, ots := range owners {
			tset.intersectWith(&ots.hard)
			tset.intersectWith(&ots.defaultMember)
		}
		if !tset.empty() {
			members.tenants[tenant] = tset
		}
		for user := range tenantUsers[tenant] {
			uset := &restrictedSets{}
			for _, ots := range owners {
				uset.intersectWith(&ots.hard)
				uset.intersectWith(ots.accountRows[user])
				pushedExts := ots.pushed[user]
				if ots.defaultMember.core != nil && !pushedExts[""] {
					uset.intersectCore(ots.defaultMember.core)
				}
				for ext, oset := range ots.defaultMember.extensions {
					if !pushedExts[ext] {
						uset.intersectExt(ext, oset)
					}
				}
			}
			if !uset.empty() || members.tenants[tenant] != nil {
				members.accounts[restrictedAccount{tenant, user}] = uset
			}
		}
	}
	if admins.empty() && members.empty() {
		return nil
	}
	return &ActionRestrictions{members: members, admins: admins}
}

// restrict narrows s's set of extension ("" for the core) to allow.
func (s *restrictedSets) restrict(extension string, allow []string) {
	if extension == "" {
		var bits actionBits
		for _, name := range allow {
			if a, ok := ParseAction(name); ok {
				bits.add(a)
			}
		}
		if s.core != nil {
			for i := range bits {
				bits[i] &= s.core[i]
			}
		}
		s.core = &bits
		return
	}
	set := make(map[string]struct{}, len(allow))
	prev, had := s.extensions[extension]
	for _, name := range allow {
		if _, in := prev[name]; had && !in {
			continue
		}
		set[name] = struct{}{}
	}
	if s.extensions == nil {
		s.extensions = map[string]map[string]struct{}{}
	}
	s.extensions[extension] = set
}

func (s *restrictedSets) allows(a Action) bool { return s == nil || s.core == nil || s.core.has(a) }

func (s *restrictedSets) allowsExtension(extension, action string) bool {
	if s == nil {
		return true
	}
	set, ok := s.extensions[extension]
	if !ok {
		return true
	}
	_, in := set[action]
	return in
}

// Allows reports whether the restrictions leave core action a to a member
// account user of tenant; user 0 (a caller without an account) is bound by
// the tenant's hard and default-member rows. At most two map lookups, no
// allocation.
func (r *ActionRestrictions) Allows(tenant, user uint, a Action) bool {
	if r == nil {
		return true
	}
	return r.members.allows(tenant, user, a)
}

// AllowsForRole reports whether the restrictions leave core action a to a
// bound caller of role, tenant and user (ADR 0101 decisions 5 and 6).
// Tenant administrators are never bound by default-member fallback rows.
func (r *ActionRestrictions) AllowsForRole(role string, tenant, user uint, a Action) bool {
	if r == nil {
		return true
	}
	if isAdministratorRole(role) {
		return r.admins.allows(tenant, user, a)
	}
	return r.members.allows(tenant, user, a)
}

// AllowsExtension is Allows for action of extension's namespace.
func (r *ActionRestrictions) AllowsExtension(tenant, user uint, extension, action string) bool {
	if r == nil {
		return true
	}
	return r.members.allowsExtension(tenant, user, extension, action)
}

// AllowsExtensionForRole is AllowsForRole for action of extension's namespace.
func (r *ActionRestrictions) AllowsExtensionForRole(role string, tenant, user uint, extension, action string) bool {
	if r == nil {
		return true
	}
	if isAdministratorRole(role) {
		return r.admins.allowsExtension(tenant, user, extension, action)
	}
	return r.members.allowsExtension(tenant, user, extension, action)
}

// Decide is the one answer to "may this caller take action a" (ADR 0101
// decisions 4 to 6): the role ceiling (Ceiling), then the action
// restrictions the server filled in when it authenticated the caller. A
// platform administrator and the local administrator are never restricted
// (ADR 0101 decision 5, ADR 0071 decision 11): either could uninstall or
// override what restricts them. A refusal by a restriction is
// CeilingActionNotAllowed; a missing level is still answered first, as
// CeilingAdministratorRequired.
func (c Claims) Decide(a Action) Ceiling {
	ceiling := c.Ceiling(a)
	if ceiling != CeilingAllows || !c.bound() {
		return ceiling
	}
	if !c.Restrictions.AllowsForRole(c.Role, c.tenant(), c.UserID, a) {
		return CeilingActionNotAllowed
	}
	return CeilingAllows
}

// MayExtension reports whether the restrictions leave action of
// extension's namespace to the caller. The route's access level stands for
// the role ceiling of an extension's action and is checked where the route
// is (ADR 0101 decision 7).
func (c Claims) MayExtension(extension, action string) bool {
	return !c.bound() || c.Restrictions.AllowsExtensionForRole(c.Role, c.tenant(), c.UserID, extension, action)
}

// bound reports whether the action restrictions bind the caller.
func (c Claims) bound() bool {
	return c.Restrictions != nil && !c.LocalAdmin && !c.PlatformAdministrator()
}

// tenant is the caller's tenant, the default one for claims without one.
func (c Claims) tenant() uint {
	if c.TenantID == 0 {
		return DefaultTenantID
	}
	return c.TenantID
}

// Actions are the core actions the caller is offered now (Offers), in
// ordinal order, by name: the console's effective action set (ADR 0101
// decision 11).
func (c Claims) Actions() []string {
	out := make([]string, 0, len(actionVocabulary))
	for _, a := range AllActions() {
		if c.Offers(a) {
			out = append(out, a.Name())
		}
	}
	return slices.Clip(out)
}
