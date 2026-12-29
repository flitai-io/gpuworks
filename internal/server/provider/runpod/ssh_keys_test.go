package runpod

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/provider"
)

func TestAuthorizePublicKeyPerAccountLockAndCancellation(t *testing.T) {
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	var closeA sync.Once
	t.Cleanup(func() { closeA.Do(func() { close(releaseA) }) })
	var onceA sync.Once
	var mu sync.Mutex
	accountKeys := map[string][]string{}
	var putsA atomic.Int32

	d := newTestDriver(t, func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "Bearer account-a" && r.Method == http.MethodGet {
			onceA.Do(func() {
				close(startedA)
				select {
				case <-releaseA:
				case <-r.Context().Done():
				}
			})
		}
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			keys := append([]string(nil), accountKeys[auth]...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
		case http.MethodPut:
			var body struct {
				Keys []string `json:"keys"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			accountKeys[auth] = body.Keys
			mu.Unlock()
			if auth == "Bearer account-a" {
				putsA.Add(1)
			}
			_, _ = w.Write([]byte(`{}`))
		}
	})

	credsA := provider.Credentials{APIKey: "account-a"}
	credsB := provider.Credentials{APIKey: "account-b"}

	doneA1 := make(chan error, 1)
	go func() {
		_, err := d.AuthorizePublicKey(t.Context(), credsA, "", platformPub)
		doneA1 <- err
	}()
	select {
	case <-startedA:
	case <-time.After(time.Second):
		t.Fatal("account-a request did not start")
	}

	// Unrelated account B must NOT block behind account A.
	doneB := make(chan error, 1)
	go func() {
		_, err := d.AuthorizePublicKey(t.Context(), credsB, "", platformPub)
		doneB <- err
	}()
	select {
	case err := <-doneB:
		if err != nil {
			t.Fatalf("unrelated account B failed: %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("unrelated account B blocked behind account A")
	}

	// A waiter on the same account A must abort promptly on ctx.Done().
	waiterCtx, cancelWaiter := context.WithCancel(t.Context())
	doneCancel := make(chan error, 1)
	go func() {
		_, err := d.AuthorizePublicKey(waiterCtx, credsA, "", platformPub)
		doneCancel <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancelWaiter()
	select {
	case err := <-doneCancel:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter err = %v, want context.Canceled", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("cancelled waiter on account A did not abort promptly")
	}

	// A second concurrent caller on account A serializes and sees the key added by caller 1.
	doneA2 := make(chan error, 1)
	go func() {
		_, err := d.AuthorizePublicKey(t.Context(), credsA, "", platformPub)
		doneA2 <- err
	}()
	time.Sleep(20 * time.Millisecond)
	closeA.Do(func() { close(releaseA) })

	for i, ch := range []chan error{doneA1, doneA2} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("account A caller %d failed: %v", i, err)
			}
		case <-time.After(time.Second):
			t.Fatalf("account A caller %d did not complete", i)
		}
	}
	if got := putsA.Load(); got != 1 {
		t.Fatalf("account A PUT count = %d, want 1 (serialized)", got)
	}
}
