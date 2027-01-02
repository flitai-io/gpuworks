//go:build linux

package liveexpand

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeHooks struct {
	caps      Capabilities
	adoptFn   func(context.Context, AdoptRequest) (AdoptResponse, error)
	promoteFn func(context.Context, PromoteRequest) (PromoteResponse, error)
}

func (f *fakeHooks) Capabilities(context.Context) Capabilities { return f.caps }
func (f *fakeHooks) Adopt(ctx context.Context, req AdoptRequest) (AdoptResponse, error) {
	return f.adoptFn(ctx, req)
}
func (f *fakeHooks) Promote(ctx context.Context, req PromoteRequest) (PromoteResponse, error) {
	return f.promoteFn(ctx, req)
}

type testRouteMux struct{ *http.ServeMux }

func (m testRouteMux) Get(pattern string, h http.HandlerFunc) {
	m.HandleFunc("GET "+pattern, h)
}

func (m testRouteMux) Post(pattern string, h http.HandlerFunc) {
	m.HandleFunc("POST "+pattern, h)
}

func TestPeerCredServerAndLiveExpandProtocol(t *testing.T) {
	dir := t.TempDir()
	euid := uint32(os.Geteuid())

	hooks := &fakeHooks{
		caps: Capabilities{
			OnlineExpand:    true,
			MemberID:        42,
			DatabaseAddress: "127.0.0.1:19001",
		},
		adoptFn: func(_ context.Context, req AdoptRequest) (AdoptResponse, error) {
			return AdoptResponse{
				ClusterID:     "0123456789abcdef0123456789abcdef",
				CAFingerprint: "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
				MemberID:      42,
				Address:       req.DatabaseAddress,
				SwapMS:        125,
			}, nil
		},
		promoteFn: func(_ context.Context, req PromoteRequest) (PromoteResponse, error) {
			return PromoteResponse{
				Promoted:     true,
				MemberCount:  3,
				BoundConsole: req.ListenConsole,
			}, nil
		},
	}
	mux := testRouteMux{http.NewServeMux()}
	RegisterHandlers(mux, hooks)
	srv, err := StartPeerCredServer(dir, SocketName, func(uid uint32) bool { return uid == euid }, mux, 10*time.Second, nil)
	if err != nil {
		t.Fatalf("StartPeerCredServer: %v", err)
	}
	defer srv.Close()

	ctx := t.Context()
	caps, supported, err := ProbeCapabilities(ctx, dir)
	if err != nil || !supported || !caps.OnlineExpand || caps.MemberID != 42 {
		t.Fatalf("ProbeCapabilities = (%+v, %v, %v)", caps, supported, err)
	}

	adopted, err := Adopt(ctx, dir, AdoptRequest{
		Listen:          "10.0.0.1:9443",
		PublicURL:       "https://10.0.0.1:9443",
		DatabaseAddress: "10.0.0.1:9001",
	})
	if err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if adopted.Address != "10.0.0.1:9001" || adopted.SwapMS != 125 {
		t.Fatalf("Adopt = %+v", adopted)
	}

	promoted, err := Promote(ctx, dir, PromoteRequest{ListenConsole: []string{"10.0.0.100:8800"}})
	if err != nil {
		t.Fatalf("Promote: %v", err)
	}
	if !promoted.Promoted || promoted.MemberCount != 3 || len(promoted.BoundConsole) != 1 || promoted.BoundConsole[0] != "10.0.0.100:8800" {
		t.Fatalf("Promote = %+v", promoted)
	}
}

func TestProbeCapabilitiesFallbackOnAbsentSocketOr404(t *testing.T) {
	ctx := t.Context()
	// Absent socket -> graceful fallback (supported=false, err=nil).
	emptyDir := t.TempDir()
	if _, supported, err := ProbeCapabilities(ctx, emptyDir); err != nil || supported {
		t.Fatalf("absent socket: supported=%v err=%v, want false, nil", supported, err)
	}

	// Older server mounting only /admin-session (404 on /expand/capabilities) -> fallback.
	oldDir := t.TempDir()
	euid := uint32(os.Geteuid())
	mux := http.NewServeMux()
	mux.HandleFunc("/admin-session", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	srv, err := StartPeerCredServer(oldDir, SocketName, func(uid uint32) bool { return uid == euid }, mux, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("StartPeerCredServer: %v", err)
	}
	defer srv.Close()

	if _, supported, err := ProbeCapabilities(ctx, oldDir); err != nil || supported {
		t.Fatalf("404 server: supported=%v err=%v, want false, nil", supported, err)
	}
}

func TestWriteBackupImageAndListenerCovers(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "snapshot.db")
	n, err := WriteBackupImage(dst, []byte("SQLite format 3\x00test"))
	if err != nil || n != 20 {
		t.Fatalf("WriteBackupImage = (%d, %v)", n, err)
	}
	// Refuses to overwrite existing file.
	if _, err := WriteBackupImage(dst, []byte("again")); err == nil {
		t.Fatal("expected overwrite refusal")
	}

	cases := []struct {
		existing string
		target   string
		want     bool
	}{
		{"0.0.0.0:8800", "10.0.0.100:8800", true},
		{"[::]:8800", "10.0.0.100:8800", true},
		{":8800", "10.0.0.100:8800", true},
		{"10.0.0.1:8800", "10.0.0.100:8800", false},
		{"10.0.0.100:8800", "10.0.0.100:8800", true},
		{"0.0.0.0:8800", "10.0.0.100:9000", false},
	}
	for _, tc := range cases {
		if got := ListenerCovers(tc.existing, tc.target); got != tc.want {
			t.Errorf("ListenerCovers(%q, %q) = %v, want %v", tc.existing, tc.target, got, tc.want)
		}
	}

	// StatusError unwraps properly.
	base := errors.New("boom")
	se := &StatusError{Status: http.StatusConflict, Code: "TEST", Err: base}
	if !errors.Is(se, base) || se.Error() != "boom" {
		t.Fatalf("StatusError unwrap failed")
	}
}

func TestPostJSONErrorUnwrapsErrUnavailableAndPreservesParams(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	euid := uint32(os.Geteuid())
	mux := http.NewServeMux()
	mux.HandleFunc("/unavailable", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusConflict, ErrorBody{
			Code:  "LIVE_EXPAND_UNAVAILABLE",
			Error: "single-member database unavailable",
		})
	})
	mux.HandleFunc("/params", func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusForbidden, ErrorBody{
			Code:   "ADMIN_SESSION_USER_REFUSED",
			Error:  "account is locked",
			Params: map[string]any{"reason": "locked"},
		})
	})
	srv, err := StartPeerCredServer(dir, SocketName, func(uid uint32) bool { return uid == euid }, mux, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("StartPeerCredServer: %v", err)
	}
	defer srv.Close()

	var out map[string]any
	err = PostJSON(ctx, dir, "/unavailable", 5*time.Second, struct{}{}, &out)
	var se *StatusError
	if !errors.Is(err, ErrUnavailable) || !errors.As(err, &se) || se.Code != "LIVE_EXPAND_UNAVAILABLE" || se.Status != http.StatusConflict {
		t.Fatalf("PostJSON(/unavailable) err = %v (se=%+v), want ErrUnavailable + StatusError(409, LIVE_EXPAND_UNAVAILABLE)", err, se)
	}

	err = PostJSON(ctx, dir, "/params", 5*time.Second, struct{}{}, &out)
	se = nil
	if !errors.As(err, &se) || se.Code != "ADMIN_SESSION_USER_REFUSED" || se.Status != http.StatusForbidden || se.Params["reason"] != "locked" {
		t.Fatalf("PostJSON(/params) err = %v (se=%+v), want Params[reason]=locked", err, se)
	}
}

func TestRegisterHandlersRejectsConcurrentOpWith409(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	mux := testRouteMux{http.NewServeMux()}
	RegisterHandlers(mux, &fakeHooks{
		adoptFn: func(ctx context.Context, _ AdoptRequest) (AdoptResponse, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return AdoptResponse{}, ctx.Err()
			}
			return AdoptResponse{ClusterID: "c1"}, nil
		},
	})
	body := `{"listen":"127.0.0.1:9443","public_url":"https://127.0.0.1:9443","database_address":"127.0.0.1:9001"}`
	firstDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/expand/adopt", strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		firstDone <- rec.Code
	}()
	<-started
	req2 := httptest.NewRequest(http.MethodPost, "/expand/adopt", strings.NewReader(body))
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	close(release)
	if code := <-firstDone; code != http.StatusOK {
		t.Fatalf("first adopt = %d, want 200", code)
	}
	if rec2.Code != http.StatusConflict || !strings.Contains(rec2.Body.String(), "LIVE_EXPAND_IN_PROGRESS") {
		t.Fatalf("concurrent adopt = %d body=%s, want 409 LIVE_EXPAND_IN_PROGRESS", rec2.Code, rec2.Body.String())
	}
	if _, _, err := ValidateAdoptAddresses("10.0.0.1:9001", "not-a-host-port", "https://10.0.0.1:9443", "0.0.0.0:8800"); err == nil {
		t.Fatal("ValidateAdoptAddresses accepted malformed enrollmentListen")
	}
}
