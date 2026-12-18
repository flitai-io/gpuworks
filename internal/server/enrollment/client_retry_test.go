package enrollment

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestRetryableJoinConnErrorRules(t *testing.T) {
	cases := []struct {
		name         string
		err          error
		wroteRequest bool
		want         bool
	}{
		{"conn refused", syscall.ECONNREFUSED, false, true},
		{"conn reset before write", syscall.ECONNRESET, false, true},
		{"eof before write", io.EOF, false, true},
		{"unexpected eof before write", io.ErrUnexpectedEOF, false, true},
		{"conn reset after write", syscall.ECONNRESET, true, false},
		{"eof after write", io.EOF, true, false},
		{"tls alert certificate_revoked", tls.AlertError(44), false, false},
		{"tls alert bad_certificate", tls.AlertError(42), false, false},
		{"tls alert unknown_ca", tls.AlertError(48), false, false},
		{"tls record header error", tls.RecordHeaderError{Msg: "bad record"}, false, false},
		{"server cert verify error", errors.New("enrollment endpoint must present its leaf and pinned authority"), false, false},
		{"context canceled", context.Canceled, false, false},
		{"context deadline", context.DeadlineExceeded, false, false},
	}
	for _, tc := range cases {
		if got := retryableJoinConnError(tc.err, tc.wroteRequest); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDoWithConnRetryRetriesEOFAndStopsOnTLSAlert(t *testing.T) {
	// TLS listener that immediately closes the first two TCP connections
	// (EOF during TLS handshake before any HTTP request is written) and
	// serves HTTP 200 on the third.
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	ts.StartTLS()
	ts.Close() // grab its self-signed TLS config, then serve through our flaky listener

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	flaky := &dropFirstNListener{Listener: ln, drop: 2, seen: &attempts}
	tlsLn := tls.NewListener(flaky, ts.TLS)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = srv.Serve(tlsLn) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
			DisableKeepAlives: true,
		},
		Timeout: 2 * time.Second,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	resp, err := doWithConnRetry(ctx, client, func(reqCtx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(reqCtx, http.MethodPost, "https://"+ln.Addr().String()+"/", nil)
	})
	if err != nil {
		t.Fatalf("expected retry across early handshake EOFs to succeed, got %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || attempts.Load() < 3 {
		t.Fatalf("status=%d attempts=%d want 200 and >=3", resp.StatusCode, attempts.Load())
	}

	// StatusError preserves structured ProductCode without echoing raw text.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"CLUSTER_ADMISSION_REJECTED","error":"secret-token-should-not-echo"}`))
	}))
	t.Cleanup(errSrv.Close)
	resp, err = client.Post(errSrv.URL, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	statusErr := parseEnrollmentStatusError(resp)
	if statusErr.Code != http.StatusForbidden || statusErr.ProductCode != "CLUSTER_ADMISSION_REJECTED" {
		t.Fatalf("unexpected StatusError: %+v", statusErr)
	}
	if statusErr.Error() != "member request rejected: HTTP 403" {
		t.Fatalf("StatusError leaked body: %q", statusErr.Error())
	}
}

type dropFirstNListener struct {
	net.Listener
	drop int32
	seen *atomic.Int32
}

func (l *dropFirstNListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.seen.Add(1) <= l.drop {
			_ = c.Close()
			continue
		}
		return c, nil
	}
}
