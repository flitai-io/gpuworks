package portgateway

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Limits bound what goes on at once. Zero fields take the defaults.
type Limits struct {
	// RecheckEvery bounds how long a visit outlives a permission withdrawn on
	// another member of a cluster.
	RecheckEvery time.Duration
	// PerContainer caps the visits to one container.
	PerContainer int
}

func (l Limits) orDefaults() Limits {
	if l.RecheckEvery == 0 {
		l.RecheckEvery = 30 * time.Second
	}
	if l.PerContainer == 0 {
		l.PerContainer = 512
	}
	return l
}

// visit is one request or connection that was let in and is not over.
type visit struct {
	target Target
	pass   pass // empty on a public port
	cancel context.CancelFunc
}

// underWay are the visits by container.
type underWay struct {
	most int // to one container

	mu sync.Mutex
	of map[string]map[*visit]struct{}
}

func newUnderWay(most int) underWay {
	return underWay{most: most, of: map[string]map[*visit]struct{}{}}
}

// begin counts a visit in, unless its container has too many.
func (u *underWay) begin(v *visit) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	visits := u.of[v.target.Container]
	if len(visits) >= u.most {
		return false
	}
	if visits == nil {
		visits = map[*visit]struct{}{}
		u.of[v.target.Container] = visits
	}
	visits[v] = struct{}{}
	return true
}

func (u *underWay) end(v *visit) {
	u.mu.Lock()
	defer u.mu.Unlock()
	visits := u.of[v.target.Container]
	if delete(visits, v); len(visits) == 0 {
		delete(u.of, v.target.Container)
	}
}

// recheck ends the visits to container, or to all for "", that admit refuses
// now. Another error than a refusal ends nothing.
func (u *underWay) recheck(container string, admit func(Target, pass) error) {
	type key struct {
		target Target
		pass   pass
	}
	alike := map[key][]*visit{}
	u.mu.Lock()
	for id, visits := range u.of {
		if container != "" && id != container {
			continue
		}
		for v := range visits {
			k := key{v.target, v.pass}
			alike[k] = append(alike[k], v)
		}
	}
	u.mu.Unlock()
	for k, visits := range alike {
		if err := admit(k.target, k.pass); errors.Is(err, ErrDenied) || errors.Is(err, ErrNotFound) {
			for _, v := range visits {
				v.cancel()
			}
		}
	}
}

// watch calls recheck for every container from time to time until ctx ends.
func watch(ctx context.Context, every time.Duration, recheck func(context.Context, string)) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			recheck(ctx, "")
		}
	}
}
