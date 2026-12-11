package menu

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Cache keeps resolved menus, so the console manifest, read on every console
// load by every viewer, costs one primary-key read of the revision and no
// resolving. A menu depends on the stored overrides (their revision), the
// catalog (fixed for the process), the viewer's role and the access of the
// features the catalog's entries name; that is the key. A new revision
// drops everything. The entries per revision are bounded by the roles times
// the feature combinations actually seen, and capped.
type Cache struct {
	catalog  Catalog
	features []string

	mu        sync.Mutex
	revision  int64
	overrides *Overrides
	layout    []LaidGroup
	menus     map[string]Menu
}

// maxCachedMenus caps the resolved menus kept for one revision.
const maxCachedMenus = 64

// NewCache returns a cache over a catalog that does not change while the
// process runs (built-in entries plus the compiled extensions'
// contributions).
func NewCache(c Catalog) *Cache {
	seen := map[string]bool{}
	var features []string
	for _, it := range c.Items {
		if it.Feature != "" && !seen[it.Feature] {
			seen[it.Feature] = true
			features = append(features, it.Feature)
		}
	}
	sort.Strings(features)
	return &Cache{catalog: c, features: features, revision: -1}
}

// Catalog is the catalog the cache resolves.
func (c *Cache) Catalog() Catalog { return c.catalog }

// Menu returns role's menu at revision. load reads the overrides; it runs
// only when revision is not the cached one.
func (c *Cache) Menu(revision int64, role Role, access AccessFunc, load func() (Overrides, error)) (Menu, error) {
	var key strings.Builder
	key.WriteString(string(role))
	for _, f := range c.features {
		key.WriteByte('|')
		a := AccessShown
		if access != nil {
			a = access(f)
		}
		key.WriteString(strconv.Itoa(int(a)))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overrides == nil || c.revision != revision {
		o, err := load()
		if err != nil {
			return Menu{}, err
		}
		// load may read a newer revision than the one asked for; cache
		// what it read under its own revision.
		c.revision, c.overrides = o.Revision, &o
		c.layout = Layout(c.catalog, o)
		c.menus = map[string]Menu{}
	}
	if m, ok := c.menus[key.String()]; ok {
		return m, nil
	}
	m := Resolve(c.layout, c.overrides.Landing, role, access)
	if len(c.menus) >= maxCachedMenus {
		c.menus = map[string]Menu{}
	}
	c.menus[key.String()] = m
	return m, nil
}
