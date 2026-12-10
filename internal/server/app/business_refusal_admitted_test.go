//go:build linux && dqlite

package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store"
)

const servedAgainLine = "business served again after refusals"

// Only a request admitted after a run of refusals started ends it: one
// admitted before, finishing later, says nothing about whether the member
// serves now (ADR 0146 decision 2.4, GWKS-897).
func TestOnlyARequestAdmittedAfterTheRunStartedEndsIt(t *testing.T) {
	b, out := newTestRefusals(time.Nanosecond)
	before := time.Now()
	b.record(refusalProofExpired)
	out.Reset()
	b.served(before)
	if !b.open.Load() || strings.Contains(out.String(), servedAgainLine) {
		t.Fatalf("a request admitted before the run ended it:\n%s", out.String())
	}
	b.served(time.Now())
	if b.open.Load() || strings.Count(out.String(), servedAgainLine) != 1 {
		t.Fatalf("a request admitted after the run started did not end it:\n%s", out.String())
	}

	// The same through the business handler: the moment the gate noted
	// stands, not the moment the request reaches business.
	early := withAdmittedAt(httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil))
	b.record(refusalProofExpired)
	out.Reset()
	var seen time.Time
	served := b.serving(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = admittedAt(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	served.ServeHTTP(httptest.NewRecorder(), early)
	if !b.open.Load() || strings.Contains(out.String(), servedAgainLine) {
		t.Fatalf("a request admitted before the run ended it on reaching business:\n%s", out.String())
	}
	if want := admittedAt(early.Context()); !seen.Equal(want) {
		t.Fatalf("business saw admission at %v, the gate noted %v", seen, want)
	}
	// A request nothing noted is admitted as it reaches business.
	served.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil))
	if b.open.Load() || strings.Count(out.String(), servedAgainLine) != 1 {
		t.Fatalf("a request admitted by the business handler did not end the run:\n%s", out.String())
	}
}

// newSlowLeader is a leader's member route that holds the forwarded requests to
// /slow until release is closed, and serves every other one.
func newSlowLeader(t *testing.T) (*reopeningLeader, chan struct{}, chan struct{}) {
	t.Helper()
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	l := &reopeningLeader{}
	l.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			arrived <- struct{}{}
			<-release
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(l.server.Close)
	return l, arrived, release
}

// slowRequest sends one public request to /slow through the gate and returns
// once the leader holds it; the returned channel yields its status.
func slowRequest(t *testing.T, m *reopeningMember, arrived <-chan struct{}) <-chan int {
	t.Helper()
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		m.gate.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/slow", nil).WithContext(context.Background()))
		done <- rec.Code
	}()
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the slow request did not reach the leader")
	}
	return done
}

// A request forwarded before this member started refusing, answered by the
// leader after, does not end the run: the line that business is served again
// comes only with a request admitted after the refusals began (GWKS-897).
func TestARelayedAnswerToAnEarlierRequestDoesNotEndARunOfRefusals(t *testing.T) {
	leader, arrived, release := newSlowLeader(t)
	m := newReopeningMember(t, leader, true)
	m.hold.endReopening("test", "")
	out := &bytes.Buffer{}
	m.gate.refusals.recoveryEvery = time.Nanosecond
	m.gate.refusals.log.Store(slog.New(slog.NewTextHandler(out, nil)))
	m.prove(t)
	m.observe(t, reopeningL1)
	m.install()

	slow := slowRequest(t, m, arrived)
	// The leader observation ages out: this member refuses business.
	m.forward.observed.Store(nil)
	if code, refusal := m.business(t); code != http.StatusServiceUnavailable || refusal != refusalNoKnownLeader {
		t.Fatalf("without a leader: %d %q", code, refusal)
	}
	m.observe(t, reopeningL1)
	out.Reset()
	close(release)
	if code := <-slow; code != http.StatusOK {
		t.Fatalf("the slow request: %d", code)
	}
	if !m.gate.refusals.open.Load() || strings.Contains(out.String(), servedAgainLine) {
		t.Fatalf("the answer to a request admitted before the refusals ended the run:\n%s", out.String())
	}
	if code, refusal := m.business(t); code != http.StatusOK || refusal != "" {
		t.Fatalf("served through the leader: %d %q", code, refusal)
	}
	if m.gate.refusals.open.Load() || strings.Count(out.String(), servedAgainLine) != 1 {
		t.Fatalf("a request admitted after the refusals did not end the run:\n%s", out.String())
	}
}

// A request forwarded before the member closed for an upgrade, answered by
// the leader while it reopens, does not end the reopening: it says nothing
// about whether business opened (ADR 0146 decision 2.4).
func TestARelayedAnswerToAnEarlierRequestDoesNotEndAReopening(t *testing.T) {
	leader, arrived, release := newSlowLeader(t)
	m := newReopeningMember(t, leader, true)
	m.hold.endReopening("test", "")
	m.prove(t)
	m.observe(t, reopeningL1)
	m.install()

	slow := slowRequest(t, m, arrived)
	m.hold.awaitSchema()
	m.hold.observePhase(store.MaintenanceServing, time.Minute)
	if !m.hold.reopening() {
		t.Fatal("the member does not reopen")
	}
	close(release)
	if code := <-slow; code != http.StatusOK {
		t.Fatalf("the slow request: %d", code)
	}
	if !m.hold.reopening() {
		t.Fatal("the answer to a request admitted before the reopening ended it")
	}
	if code, refusal := m.business(t); code != http.StatusOK || refusal != "" {
		t.Fatalf("served through the leader: %d %q", code, refusal)
	}
	if m.hold.reopening() {
		t.Fatal("a request admitted during the reopening, served through the leader, did not end it")
	}
}
