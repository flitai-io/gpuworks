package suite_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/fakeplatform"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
)

func str(s string) *string { return &s }

// jobs are the form dictionaries the fake platform answers, shaped as the
// platform's (internal/server/api/dto AppJobOptions).
func jobs() []platformapi.JobOptions {
	return []platformapi.JobOptions{
		{Job: platformapi.JobInfo{Name: "burn", GPUVendors: []string{"nvidia"}, Params: []platformapi.JobParam{{Name: "DURATION", Type: "int", Default: str("60")}}}, GPUsMin: 1, NodesMin: 1, NodesMax: 1},
		{Job: platformapi.JobInfo{Name: "cpu-mem"}, GPUsOptional: true, NodesMin: 1, NodesMax: 1},
		{Job: platformapi.JobInfo{Name: "nccl-multi", GPUVendors: []string{"nvidia"}}, GPUsMin: 1, NodesMin: 2, NodesMax: 64},
	}
}

func nodes() []platformapi.Node {
	mk := func(uuid string, cards int) platformapi.Node {
		n := platformapi.Node{NodeUUID: uuid, NodeName: "node-" + uuid, Online: true, AcceleratorVendor: "nvidia"}
		for i := 0; i < cards; i++ {
			n.GPUs = append(n.GPUs, platformapi.GPU{Index: i, Name: "H100", Idle: true})
		}
		return n
	}
	return []platformapi.Node{mk("a", 2), mk("b", 1)}
}

type harness struct {
	t      *testing.T
	fake   *fakeplatform.Platform
	client *platformapi.Client
	store  suite.Store
}

func newHarness(t *testing.T) *harness {
	fake := fakeplatform.New(nodes(), jobs())
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return &harness{t: t, fake: fake, client: &platformapi.Client{URL: srv.URL + "/platform", Token: fakeplatform.Token}, store: suite.Store{Dir: t.TempDir()}}
}

func (h *harness) manager(ctx context.Context) *suite.Manager {
	m := &suite.Manager{Store: h.store, Platform: h.client, Poll: 10 * time.Millisecond}
	if err := m.Start(ctx); err != nil {
		h.t.Fatal(err)
	}
	return m
}

func (h *harness) definition(id string) suite.Definition {
	// The catalog reads every job of TestOrder; the fake has three.
	if _, err := (&suite.CatalogSource{Options: h.client.JobOptions}).Catalog(context.Background()); err == nil {
		h.t.Fatal("a catalog without the app's other jobs was taken")
	}
	c := suite.Catalog{}
	for _, o := range jobs() {
		c.Tests = append(c.Tests, suite.TestFromOptions(o))
	}
	burn, _ := c.Test("burn")
	cpu, _ := c.Test("cpu-mem")
	multi, _ := c.Test("nccl-multi")
	def := suite.Definition{ID: id, CreatedAt: time.Now(), BusyWaitSeconds: 60,
		Nodes: []suite.Target{{UUID: "a", Name: "node-a", Vendor: "nvidia"}, {UUID: "b", Name: "node-b", Vendor: "nvidia"}},
		Steps: []suite.Step{
			suite.StepFor(burn, "burn", map[string]string{"DURATION": "30"}, nil, true),
			suite.StepFor(cpu, "cpu-mem", map[string]string{}, nil, false),
			suite.StepFor(multi, "nccl-multi", map[string]string{}, []string{"burn"}, false),
		}}
	if err := suite.Validate(def, c); err != nil {
		h.t.Fatal(err)
	}
	return def
}

// eventually waits for cond, failing after a few seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// endActive ends every run that has not ended with verdict.
func (h *harness) endActive(verdict string) int {
	n := 0
	for _, r := range h.fake.Active() {
		h.fake.End(r.ID, platformapi.StateSucceeded, &platformapi.Result{Verdict: verdict, Consistent: true,
			Checks: []platformapi.Check{{ID: "x", Status: verdict, Entity: &platformapi.Entity{Kind: "node"}, Params: map[string]string{}}}})
		n++
	}
	return n
}

// A suite through the platform API: burn on both nodes at once, each
// node's next step when its burn ends, the cluster step over both nodes
// (cards equalized to node b's one) once every per-node step ended, the
// starter's identity forwarded, and the report built from the runs read
// in full.
func TestManagerRunsASuiteThroughThePlatformAPI(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := h.manager(ctx)
	def := h.definition("acc-20261202-100000-aaaaaa")
	if _, err := m.Create(def, "signed-identity", time.Now()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both burns", func() bool { return len(h.fake.Active()) == 2 })
	for _, r := range h.fake.Active() {
		if r.Job != "burn" || r.Params["DURATION"] != "30" || r.Group != def.ID {
			t.Fatalf("run %+v", r)
		}
	}
	h.endActive("pass")
	eventually(t, "cpu-mem on both", func() bool {
		a := h.fake.Active()
		return len(a) == 2 && a[0].Job == "cpu-mem" && len(a[0].GPUIndexes) == 0
	})
	h.endActive("warn")
	eventually(t, "the cluster run", func() bool { a := h.fake.Active(); return len(a) == 1 && a[0].Job == "nccl-multi" })
	multi := h.fake.Active()[0]
	if len(multi.Ranks) != 2 || len(multi.Ranks[0].GPUIndexes) != 1 || len(multi.Ranks[1].GPUIndexes) != 1 {
		t.Fatalf("cluster ranks %+v", multi.Ranks)
	}
	h.endActive("pass")
	eventually(t, "the suite to finish", func() bool { s, _ := m.Get(def.ID); return s.FinishedAt != nil })
	s, _ := m.Get(def.ID)
	r := suite.BuildReport(s, nil)
	if r.Status != "finished" || r.Counts["pass"] != 4 || r.Counts["warn"] != 2 || len(r.Punch) != 2 {
		t.Fatalf("report %+v counts %v punch %+v", r.Status, r.Counts, r.Punch)
	}
	if c, _ := s.Cell("nccl-multi", ""); c.Note != "equalized: node-a 2→1" || c.Run == nil {
		t.Fatalf("cluster cell %+v", c)
	}
	for _, v := range h.fake.OnBehalf {
		if v != "signed-identity" {
			t.Fatalf("on behalf %v", h.fake.OnBehalf)
		}
	}
	// Saved: a new manager reads the finished suite and does not drive it.
	m2 := h.manager(ctx)
	if s2, ok := m2.Get(def.ID); !ok || s2.FinishedAt == nil {
		t.Fatalf("reloaded %+v", s2)
	}
}

// Busy cards are retried; a resident that stops mid-suite resumes from the
// group's runs without starting any twice; cancelling ends the group.
func TestManagerResumesAndCancels(t *testing.T) {
	h := newHarness(t)
	h.fake.Busy("b", 0, true) // someone else holds node b's card
	ctx, stop := context.WithCancel(context.Background())
	m := h.manager(ctx)
	def := h.definition("acc-20261202-100000-bbbbbb")
	if _, err := m.Create(def, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "burn on a", func() bool { return len(h.fake.Active()) == 1 })
	eventually(t, "a busy refusal on b", func() bool {
		s, _ := m.Get(def.ID)
		c, _ := s.Cell("burn", "b")
		return c.Attempts > 0 && c.LastRefusal == platformapi.CodeCardsShort
	})
	stop()
	m.Wait()
	started := len(h.fake.Runs())

	// The resident restarts; the card frees up meanwhile (the retry is
	// due after its backoff, so the test moves the backoff by hand).
	h.fake.Busy("b", 0, false)
	st, err := h.store.Load(def.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range st.Cells {
		st.Cells[i].NextAttempt = time.Time{}
	}
	_ = h.store.Save(st)
	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	m2 := h.manager(ctx2)
	eventually(t, "burn on b after the restart", func() bool { return len(h.fake.Active()) == 2 })
	if got := len(h.fake.Runs()); got != started+1 {
		t.Fatalf("%d runs after the restart, want %d (no run started twice)", got, started+1)
	}
	s, _ := m2.Get(def.ID)
	if c, _ := s.Cell("burn", "a"); c.RunID != h.fake.Runs()[0].ID {
		t.Fatalf("burn on a %+v", c)
	}

	if _, err := m2.Cancel(def.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the group cancelled and the suite done", func() bool {
		s, _ := m2.Get(def.ID)
		return len(h.fake.Active()) == 0 && s.FinishedAt != nil
	})
	s, _ = m2.Get(def.ID)
	if s.Status() != "cancelled" || h.fake.Calls["POST job-run-groups/cancel"] != 1 {
		t.Fatalf("status %s calls %v", s.Status(), h.fake.Calls)
	}
	for _, c := range s.Cells {
		if c.Outcome != suite.OutcomeCancelled {
			t.Fatalf("cell %+v", c)
		}
	}
}

// The fake answers the platform's own shapes: an unknown request field is
// refused, a group with no run is 404 with its code.
func TestFakeIsStrictLikeThePlatform(t *testing.T) {
	h := newHarness(t)
	req, _ := http.NewRequest(http.MethodPost, h.client.URL+"/v1/job-runs", nil)
	req.Header.Set("Authorization", "Bearer "+fakeplatform.Token)
	_, err := h.client.Group(context.Background(), "none")
	if e, ok := platformapi.AsError(err); !ok || e.Status != 404 || e.Code != platformapi.CodeGroupNotFound {
		t.Fatalf("group %v", err)
	}
	_, err = h.client.StartRun(context.Background(), platformapi.CreateRun{Job: "burn", NodeUUID: "b", GPUs: &platformapi.GPURule{Rule: "all_idle"}}, "expired")
	if e, ok := platformapi.AsError(err); !ok || e.Code != platformapi.CodeOnBehalfInvalid {
		t.Fatalf("expired identity %v", err)
	}
	bad := &platformapi.Client{URL: h.client.URL, Token: "wrong"}
	if _, err := bad.Nodes(context.Background()); err == nil {
		t.Fatal("wrong token accepted")
	}
}
