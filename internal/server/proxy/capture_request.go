package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/debuglog"
)

// captureRequest only reads the replay copy. The gateway sends its own reader
// to the engine even if recording fails or the exchange exceeds its budget.
func (c *exchangeCapture) captureRequest(r *http.Request, maxBody int64) {
	if c == nil {
		return
	}
	query := ""
	if r.URL.RawQuery != "" {
		query = "[redacted]"
	}
	fields := map[string]any{"t": "request", "method": r.Method, "path": r.URL.Path, "query": query, "headers": capturedHeaders(r.Header)}
	if r.GetBody == nil {
		c.event(fields)
		return
	}
	if r.ContentLength > debuglog.RequestCaptureBytes {
		c.event(map[string]any{"t": "truncated", "reason": "request_limit"})
		return
	}
	body, err := r.GetBody()
	if err != nil {
		c.event(fields)
		return
	}
	defer body.Close()
	fields["at_ms"] = float64(time.Since(c.started).Microseconds()) / 1000
	meta, err := json.Marshal(fields)
	if err != nil {
		return
	}
	// Use the proxy's existing memory threshold and private spill file. The
	// budget is checked on encoded bytes before either sink sees the event.
	staging := newReplayWriter(debuglog.RequestCaptureBytes)

	if _, err = staging.Write(meta[:len(meta)-1]); err == nil {
		_, err = io.WriteString(staging, ",\"body\":\"")
	}
	if err == nil {
		err = writeQuotedBody(staging, io.LimitReader(body, maxBody))
	}
	if err == nil {
		_, err = io.WriteString(staging, "\"}\n")
	}
	if err != nil {
		reason := "request_unavailable"
		staging.Abort()
		if requestRefusal(err).code == ErrorRequestTooLarge {
			reason = "request_limit"
		}
		c.event(map[string]any{"t": "truncated", "reason": reason})
		return
	}
	record, err := staging.Close()
	if err != nil {
		return
	}
	defer record.Close()
	var src io.ReaderAt = bytes.NewReader(record.mem)
	if record.file != nil {
		src = record.file
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		_, _ = debuglog.WriteRecord(c.w, src, record.size)
	}
}

// Marshal bounded slices as one JSON string. A split through a multibyte
// character must not change the recorded prompt.
func writeQuotedBody(w io.Writer, body io.Reader) error {
	const chunk = 32 << 10
	reader := bufio.NewReaderSize(body, chunk)
	for {
		p, readErr := reader.Peek(chunk)
		if len(p) == 0 {
			return endOfBody(readErr)
		}
		n := len(p)
		if readErr == nil {
			start := n - 1
			for start > n-utf8.UTFMax && !utf8.RuneStart(p[start]) {
				start--
			}
			if !utf8.FullRune(p[start:]) {
				n = start
			}
		}
		encoded, err := json.Marshal(string(p[:n]))
		if err != nil {
			return err
		}
		if _, err := w.Write(encoded[1 : len(encoded)-1]); err != nil {
			return err
		}
		_, _ = reader.Discard(n)
		if readErr != nil {
			return endOfBody(readErr)
		}
	}
}

func endOfBody(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
