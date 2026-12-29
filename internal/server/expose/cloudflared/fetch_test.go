package cloudflared

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// payload returns incompressible bytes so a truncation is a real one.
func payload(t *testing.T, n int) []byte {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return buf
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// recordingServer serves data with Range support and remembers what it saw.
type recordingServer struct {
	mu       sync.Mutex
	requests []string // the Range header of each request
	handler  func(w http.ResponseWriter, r *http.Request, attempt int)
}

func (s *recordingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	attempt := len(s.requests) + 1
	s.requests = append(s.requests, r.Header.Get("Range"))
	s.mu.Unlock()
	s.handler(w, r, attempt)
}

func (s *recordingServer) ranges() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func TestDownloadVerifiesAndRenames(t *testing.T) {
	data := payload(t, 256<<10)
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, _ int) {
		http.ServeContent(w, r, "pkg", time.Now(), bytes.NewReader(data))
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "pkg.deb")
	var progress []int64
	err := Download(context.Background(), srv.Client(), DownloadRequest{
		URL:      srv.URL + "/pkg.deb",
		Dest:     dest,
		SHA256:   digestOf(data),
		Size:     int64(len(data)),
		Progress: func(done, _ int64) { progress = append(progress, done) },
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(data) {
		t.Fatalf("downloaded %d bytes, want %d", len(got), len(data))
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Error("the partial file must be renamed away, not left behind")
	}
	if len(progress) == 0 {
		t.Error("progress was never reported")
	}
}

// TestDownloadResumesAfterInterruption is the case the measured link actually
// produces: the transfer stops partway, and the next attempt continues with a
// Range rather than starting over.
func TestDownloadResumesAfterInterruption(t *testing.T) {
	data := payload(t, 256<<10)
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, attempt int) {
		if attempt == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data[:len(data)/3])
			return // the connection closes early
		}
		http.ServeContent(w, r, "pkg", time.Now(), bytes.NewReader(data))
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "pkg.deb")
	err := Download(context.Background(), srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       dest,
		SHA256:     digestOf(data),
		Size:       int64(len(data)),
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(data) || digestOf(got) != digestOf(data) {
		t.Fatalf("resumed download is wrong: %d bytes", len(got))
	}
	ranges := rec.ranges()
	if len(ranges) < 2 {
		t.Fatalf("expected a second attempt, saw %d requests", len(ranges))
	}
	if ranges[1] == "" {
		t.Error("the retry must carry a Range header to resume instead of restarting")
	}
}

func TestDownloadRejectsWrongDigest(t *testing.T) {
	data := payload(t, 64<<10)
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, _ int) {
		http.ServeContent(w, r, "pkg", time.Now(), bytes.NewReader(data))
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "pkg.deb")
	err := Download(context.Background(), srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       dest,
		SHA256:     digestOf([]byte("something else")),
		Size:       int64(len(data)),
		Attempts:   1,
		RetryDelay: time.Millisecond,
	})
	if err == nil {
		t.Fatal("a digest mismatch must fail the download")
	}
	if _, statErr := os.Stat(dest); statErr == nil {
		t.Error("nothing may be renamed into place when the digest does not match")
	}
	if _, statErr := os.Stat(dest + ".part"); statErr == nil {
		t.Error("bytes known to be wrong must not be kept for a resume")
	}
}

func TestDownloadRejectsWrongSize(t *testing.T) {
	data := payload(t, 32<<10)
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, _ int) {
		http.ServeContent(w, r, "pkg", time.Now(), bytes.NewReader(data))
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	err := Download(context.Background(), srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       filepath.Join(t.TempDir(), "pkg.deb"),
		Size:       int64(len(data)) + 1,
		Attempts:   1,
		RetryDelay: time.Millisecond,
	})
	if err == nil {
		t.Fatal("a size mismatch must fail the download")
	}
}

func TestDownloadRetriesServerErrors(t *testing.T) {
	data := payload(t, 32<<10)
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, attempt int) {
		if attempt < 3 {
			http.Error(w, "busy", http.StatusInternalServerError)
			return
		}
		http.ServeContent(w, r, "pkg", time.Now(), bytes.NewReader(data))
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "pkg.deb")
	err := Download(context.Background(), srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       dest,
		SHA256:     digestOf(data),
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Download should have retried past the 500s: %v", err)
	}
	if len(rec.ranges()) != 3 {
		t.Errorf("requests = %d, want 3 (two failures then success)", len(rec.ranges()))
	}
}

func TestDownloadHonoursContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusInternalServerError)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := Download(ctx, srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       filepath.Join(t.TempDir(), "pkg.deb"),
		Attempts:   5,
		RetryDelay: time.Second,
	})
	if err == nil {
		t.Fatal("a cancelled download must stop retrying")
	}
}

func TestDefaultClientHasNoOverallTimeout(t *testing.T) {
	c := DefaultClient()
	if c.Timeout != 0 {
		t.Fatalf("DefaultClient().Timeout = %v, want 0 (bounded by header + idle timeouts, not overall client timeout)", c.Timeout)
	}
}

func TestDownloadMidTransferStallAbortsAndResumesViaRange(t *testing.T) {
	data := payload(t, 128<<10)
	first := len(data) / 3
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, attempt int) {
		if attempt == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data[:first])
			_ = http.NewResponseController(w).Flush()
			// Stall mid-body without closing the connection.
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "pkg", time.Now(), bytes.NewReader(data))
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	prevIdle := defaultIdleTimeout
	defaultIdleTimeout = 120 * time.Millisecond
	t.Cleanup(func() { defaultIdleTimeout = prevIdle })

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	dest := filepath.Join(t.TempDir(), "pkg.deb")
	started := time.Now()
	err := Download(ctx, srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       dest,
		SHA256:     digestOf(data),
		Size:       int64(len(data)),
		Attempts:   3,
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Download after mid-body stall failed (%v): %v", time.Since(started), err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded bytes mismatch: len=%d err=%v", len(got), err)
	}
	ranges := rec.ranges()
	if len(ranges) != 2 || ranges[1] != "bytes="+strconv.Itoa(first)+"-" {
		t.Fatalf("ranges = %v, want [\"\" \"bytes=%d-\"]", ranges, first)
	}
}

func TestDownloadSlowSteadyStreamSucceedsPastIdleTimeout(t *testing.T) {
	data := payload(t, 64<<10)
	chunks := 6
	step := len(data) / chunks
	rec := &recordingServer{handler: func(w http.ResponseWriter, r *http.Request, _ int) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		for off := 0; off < len(data); off += step {
			end := min(off+step, len(data))
			if _, err := w.Write(data[off:end]); err != nil {
				return
			}
			_ = http.NewResponseController(w).Flush()
			if end < len(data) {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(40 * time.Millisecond):
				}
			}
		}
	}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	prevIdle := defaultIdleTimeout
	defaultIdleTimeout = 120 * time.Millisecond
	t.Cleanup(func() { defaultIdleTimeout = prevIdle })

	dest := filepath.Join(t.TempDir(), "pkg.deb")
	err := Download(t.Context(), srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       dest,
		SHA256:     digestOf(data),
		Size:       int64(len(data)),
		Attempts:   1,
		RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("slow steady stream should succeed past idle timeout: %v", err)
	}
	if len(rec.ranges()) != 1 {
		t.Fatalf("expected 1 attempt, got %d", len(rec.ranges()))
	}
}

func TestDownloadRepeatedStallReturnsDeadlineExceeded(t *testing.T) {
	data := payload(t, 32<<10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data[:1024])
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	prevIdle := defaultIdleTimeout
	defaultIdleTimeout = 80 * time.Millisecond
	t.Cleanup(func() { defaultIdleTimeout = prevIdle })

	err := Download(t.Context(), srv.Client(), DownloadRequest{
		URL:        srv.URL + "/pkg.deb",
		Dest:       filepath.Join(t.TempDir(), "pkg.deb"),
		Attempts:   2,
		RetryDelay: time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("repeated stall err = %v, want context.DeadlineExceeded", err)
	}
}
