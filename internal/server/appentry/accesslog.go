package appentry

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"time"
)

type logInfoKey struct{}

// logInfo is filled in by the handler for the access log record.
type logInfo struct{ instance string }

func setInstance(r *http.Request, id string) {
	if info, ok := r.Context().Value(logInfoKey{}).(*logInfo); ok {
		info.instance = id
	}
}

// accessLog records one line per request: method, path, port, instance,
// status, size and duration. Never the query, which carries tickets, and
// never bodies or headers, which are the application's.
func (s *Service) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		info := &logInfo{}
		r = r.WithContext(context.WithValue(r.Context(), logInfoKey{}, info))
		rw := &statusWriter{ResponseWriter: w}
		defer func() {
			s.log.Info("app entry request", "method", r.Method, "path", r.URL.Path, "port", localPort(r),
				"instance", info.instance, "status", rw.statusCode(), "bytes", rw.bytes,
				"duration_ms", time.Since(started).Seconds()*1000)
		}()
		next.ServeHTTP(rw, r)
	})
}

// statusWriter records the status and size while keeping Flush and Hijack
// reachable for streaming and upgraded responses.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil && w.status == 0 {
		w.status = http.StatusSwitchingProtocols
	}
	return c, rw, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
