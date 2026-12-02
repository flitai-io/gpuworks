package suite

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
)

// TestOrder is the app's tests in the order a suite lists them: quick
// software checks first, then the GPU tests, the tests without a GPU, and
// the cluster test last.
var TestOrder = []string{"dcgm-diag", "burn", "nvbandwidth", "nccl-single", "nccl-nic", "storage-fio", "cpu-mem", "nccl-multi"}

// Test is one test a suite can run: one of the app's jobs as the platform
// describes it (the console's form dictionary), so the app holds no second
// copy of titles, defaults or bounds.
type Test struct {
	Name  string
	Title platformapi.Text
	Scope Scope
	// NoGPUs: the job's cards are optional; a suite runs it with none.
	NoGPUs  bool
	Vendors []string
	Params  []platformapi.JobParam
}

// Param is the parameter name of the test.
func (t Test) Param(name string) (platformapi.JobParam, bool) {
	for _, p := range t.Params {
		if p.Name == name {
			return p, true
		}
	}
	return platformapi.JobParam{}, false
}

// Catalog is the app's tests.
type Catalog struct {
	Tests []Test
}

// Test is the test named name.
func (c Catalog) Test(name string) (Test, bool) {
	for _, t := range c.Tests {
		if t.Name == name {
			return t, true
		}
	}
	return Test{}, false
}

// TestFromOptions reads a test from the platform's job options: a job
// that spans at least two nodes is a cluster test.
func TestFromOptions(o platformapi.JobOptions) Test {
	t := Test{Name: o.Job.Name, Title: o.Job.Title, Scope: PerNode, NoGPUs: o.GPUsOptional, Vendors: o.Job.GPUVendors, Params: o.Job.Params}
	if o.NodesMin > 1 {
		t.Scope = Cluster
	}
	return t
}

// CatalogSource reads the catalog from the platform once and keeps it: an
// instance's jobs do not change while it runs (a new import restarts it).
type CatalogSource struct {
	Options func(ctx context.Context, job string) (platformapi.JobOptions, error)
	mu      sync.Mutex
	cat     *Catalog
}

// Catalog returns the catalog, reading it on first use.
func (s *CatalogSource) Catalog(ctx context.Context) (Catalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cat != nil {
		return *s.cat, nil
	}
	var cat Catalog
	for _, name := range TestOrder {
		o, err := s.Options(ctx, name)
		if err != nil {
			return Catalog{}, fmt.Errorf("job %s: %w", name, err)
		}
		cat.Tests = append(cat.Tests, TestFromOptions(o))
	}
	s.cat = &cat
	return cat, nil
}

// CheckParams validates the values given for t's parameters the way the
// job reads them (types, bounds, options); an empty value takes the
// default. Unknown names are refused.
func CheckParams(t Test, given map[string]string) error {
	var table []kit.Param
	for _, p := range t.Params {
		kp := kit.Param{Name: p.Name, Type: kit.ParamType(p.Type), Min: p.Min, Max: p.Max, Options: p.Options}
		if p.Default != nil {
			kp.Default = *p.Default
		}
		table = append(table, kp)
	}
	var errs []error
	for name := range given {
		if _, ok := t.Param(name); !ok {
			errs = append(errs, fmt.Errorf("%s has no parameter %s", t.Name, name))
		}
	}
	if _, err := kit.ReadParams(table, func(name string) (string, bool) { v, ok := given[name]; return v, ok }); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Validate checks a definition against the catalog: at least one node and
// one step, steps of known tests at their test's scope with unique IDs,
// parameters the job accepts, needs naming an earlier per-node step, and a
// busy wait of at least a minute.
func Validate(def Definition, cat Catalog) error {
	var errs []error
	if len(def.Nodes) == 0 {
		errs = append(errs, errors.New("no node selected"))
	}
	if len(def.Steps) == 0 {
		errs = append(errs, errors.New("no test selected"))
	}
	if def.BusyWaitSeconds < 60 {
		errs = append(errs, errors.New("busy wait must be at least a minute"))
	}
	seen := map[string]Scope{}
	for i, st := range def.Steps {
		t, ok := cat.Test(st.Test)
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("step %d: unknown test %q", i+1, st.Test))
			continue
		case st.ID == "" || strings.ContainsAny(st.ID, " /?#&"):
			errs = append(errs, fmt.Errorf("step %d: id %q", i+1, st.ID))
		case seen[st.ID] != "":
			errs = append(errs, fmt.Errorf("step %d: id %s used twice", i+1, st.ID))
		case st.Scope != t.Scope:
			errs = append(errs, fmt.Errorf("step %s: %s runs %s, not %s", st.ID, st.Test, t.Scope, st.Scope))
		}
		for _, need := range st.Needs {
			if seen[need] != PerNode {
				errs = append(errs, fmt.Errorf("step %s: needs %s, which is not an earlier per-node step", st.ID, need))
			}
		}
		if err := CheckParams(t, st.Params); err != nil {
			errs = append(errs, fmt.Errorf("step %s: %s", st.ID, kit.ErrorText(err)))
		}
		seen[st.ID] = st.Scope
	}
	return errors.Join(errs...)
}

// StepFor completes a step of test t: its scope, cards and vendors from
// the catalog.
func StepFor(t Test, id string, params map[string]string, needs []string, stop bool) Step {
	return Step{ID: id, Test: t.Name, Params: params, Scope: t.Scope, Needs: needs, StopNodeOnFail: stop, NoGPUs: t.NoGPUs, Vendors: t.Vendors}
}

// MinutesText shows seconds as whole minutes.
func MinutesText(seconds int) string { return strconv.Itoa(seconds / 60) }
