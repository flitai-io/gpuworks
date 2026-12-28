package digitalocean

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/provider"
)

func TestAuthorizePublicKeyRegistersTheKeyAndKeepsTheOthers(t *testing.T) {
	d, f := newFake(t)
	userLine, _ := newTestKey(t, "MatheMatrix@foxmail.com")
	f.addKey(t, "MatheMatrix@foxmail.com", userLine)
	userKey := f.keys[0]

	platform, platformFP := newTestKey(t, "gpuworks")
	check, err := d.AuthorizePublicKey(t.Context(), testCreds, "", platform+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if check.Code != "CHECK_PLATFORM_KEY_ACCOUNT_ADDED" || check.Params["provider"] != "digitalocean" || !strings.Contains(check.Message, "afterwards") || !strings.Contains(check.Message, "SSH key or password") {
		t.Errorf("check does not say that only later droplets get the key: %+v", check)
	}
	posts := f.calls(http.MethodPost, "/v2/account/keys")
	if len(posts) != 1 || posts[0].Body["name"] != "gpuworks-platform" || posts[0].Body["public_key"] != platform || len(posts[0].Body) != 2 {
		t.Fatalf("POST /v2/account/keys = %+v", posts)
	}
	if len(f.keys) != 2 || f.keys[1]["fingerprint"] != platformFP {
		t.Errorf("keys = %v", f.keys)
	}
	if f.keys[0]["id"] != userKey["id"] || f.keys[0]["name"] != "MatheMatrix@foxmail.com" || f.keys[0]["public_key"] != userLine {
		t.Errorf("the user's key changed: %v", f.keys[0])
	}
	for _, r := range f.requests {
		if r.Method != http.MethodGet && !(r.Method == http.MethodPost && r.Path == "/v2/account/keys") {
			t.Errorf("unexpected write %s %s", r.Method, r.Path)
		}
	}
}

func TestAuthorizePublicKeyReusesAKeyAlreadyInTheAccount(t *testing.T) {
	d, f := createFake(t)
	line, fingerprint := newTestKey(t, "uploaded by hand")
	f.addKey(t, "my-laptop", line)
	// The same key, as the server holds it: another comment.
	check, err := d.AuthorizePublicKey(t.Context(), testCreds, "401", strings.Fields(line)[0]+" "+strings.Fields(line)[1]+" gpuworks-platform")
	if err != nil {
		t.Fatal(err)
	}
	if check.Code != "CHECK_PLATFORM_KEY_ACCOUNT_PRESENT" || !strings.Contains(check.Message, "already") || !strings.Contains(check.Message, "my-laptop") {
		t.Errorf("check = %+v", check)
	}
	if n := len(f.calls(http.MethodPost, "/v2/account/keys")); n != 0 || len(f.keys) != 1 {
		t.Errorf("the key was registered again: %d posts, %d keys", n, len(f.keys))
	}
	// A droplet created next gets that key, whatever its name.
	if _, err := d.CreateInstance(t.Context(), testCreds, mustRegion("nyc2", "gpu-h100x1-80gb")); err != nil {
		t.Fatal(err)
	}
	keys, _ := lastCreate(t, f)["ssh_keys"].([]any)
	if len(keys) != 1 || keys[0] != fingerprint {
		t.Errorf("ssh_keys = %v, want only %s", keys, fingerprint)
	}
}

func TestAuthorizePublicKeyRefusesAMalformedKey(t *testing.T) {
	d, f := newFake(t)
	for _, key := range []string{"", "   ", "ssh-ed25519"} {
		if _, err := d.AuthorizePublicKey(t.Context(), testCreds, "", key); err == nil {
			t.Errorf("accepted %q", key)
		}
	}
	if len(f.requests) != 0 {
		t.Errorf("requests sent: %v", f.requests)
	}
}

func TestAuthorizePublicKeyFollowsTheKeyListPages(t *testing.T) {
	d, f := newFake(t)
	line, _ := newTestKey(t, "")
	for i := 0; i < 205; i++ {
		other, _ := newTestKey(t, "")
		f.addKey(t, "k", other)
	}
	f.addKey(t, "on-page-2", line)
	if _, err := d.AuthorizePublicKey(t.Context(), testCreds, "", line); err != nil {
		t.Fatal(err)
	}
	if n := len(f.calls(http.MethodPost, "/v2/account/keys")); n != 0 {
		t.Errorf("a key on the second page was registered again")
	}
}

func TestAuthorizePublicKeyErrors(t *testing.T) {
	line, _ := newTestKey(t, "")
	d, f := newFake(t)
	if _, err := d.AuthorizePublicKey(t.Context(), badCreds, "", line); err == nil || !strings.Contains(err.Error(), "Unauthorized") {
		t.Errorf("bad token: %v", err)
	}
	f.pageFailures = map[string]int{"1": http.StatusForbidden}
	if _, err := d.AuthorizePublicKey(t.Context(), testCreds, "", line); err == nil {
		t.Error("a failed key listing was ignored")
	}
}

// With no key registered by this server, a key named gpuworks-platform in
// the account is the platform key a created droplet gets.
func TestCreateFindsThePlatformKeyByName(t *testing.T) {
	d, f := createFake(t)
	line, fingerprint := newTestKey(t, "")
	other, _ := newTestKey(t, "")
	f.addKey(t, "someone-else", other)
	f.addKey(t, "gpuworks-platform", line)
	if _, err := d.CreateInstance(t.Context(), testCreds, mustRegion("nyc2", "gpu-h100x1-80gb")); err != nil {
		t.Fatal(err)
	}
	keys, _ := lastCreate(t, f)["ssh_keys"].([]any)
	if len(keys) != 1 || keys[0] != fingerprint {
		t.Errorf("ssh_keys = %v, want only %s", keys, fingerprint)
	}
}

func mustRegion(region, size string) provider.CreateInstanceRequest {
	return provider.CreateInstanceRequest{Region: region, Extra: map[string]string{"size": size}}
}

func TestAuthorizePublicKeyPerAccountLockAndCancellation(t *testing.T) {
	line, fp := newTestKey(t, "gpuworks")
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	var closeA sync.Once
	t.Cleanup(func() { closeA.Do(func() { close(releaseA) }) })
	var onceA sync.Once
	var mu sync.Mutex
	keysByAuth := map[string][]accountKey{}
	var postsA atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "Bearer token-a" && r.Method == http.MethodGet {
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
			list := append([]accountKey(nil), keysByAuth[auth]...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ssh_keys": list,
				"meta":     map[string]int{"total": len(list)},
			})
		case http.MethodPost:
			var body struct {
				Name      string `json:"name"`
				PublicKey string `json:"public_key"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			k := accountKey{ID: 1, Name: body.Name, Fingerprint: fp, PublicKey: body.PublicKey}
			mu.Lock()
			keysByAuth[auth] = append(keysByAuth[auth], k)
			mu.Unlock()
			if auth == "Bearer token-a" {
				postsA.Add(1)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"ssh_key": k})
		}
	}))
	t.Cleanup(srv.Close)

	d := New()
	d.baseURL = srv.URL
	d.sleep = func(context.Context, time.Duration) error { return nil }

	credsA := provider.Credentials{APIKey: "token-a"}
	credsB := provider.Credentials{APIKey: "token-b"}

	doneA1 := make(chan error, 1)
	go func() {
		_, err := d.AuthorizePublicKey(t.Context(), credsA, "", line)
		doneA1 <- err
	}()
	select {
	case <-startedA:
	case <-time.After(time.Second):
		t.Fatal("token-a request did not start")
	}

	// Unrelated account B must NOT block behind account A.
	doneB := make(chan error, 1)
	go func() {
		_, err := d.AuthorizePublicKey(t.Context(), credsB, "", line)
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
		_, err := d.AuthorizePublicKey(waiterCtx, credsA, "", line)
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
		_, err := d.AuthorizePublicKey(t.Context(), credsA, "", line)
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
	if got := postsA.Load(); got != 1 {
		t.Fatalf("account A POST count = %d, want 1 (serialized)", got)
	}
}
