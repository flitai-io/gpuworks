package sandboxapi

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
)

// isUpgrade reports a request asking to take over the connection, as exec
// start does (Connection: Upgrade, Upgrade: tcp).
func isUpgrade(r *http.Request) bool {
	if r.Header.Get("Upgrade") == "" {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "upgrade") {
				return true
			}
		}
	}
	return false
}

// closeWriter is a connection that can be half-closed (unix and TCP).
type closeWriter interface{ CloseWrite() error }

// forwardUpgrade splices an upgrade request through to the daemon. The request
// goes on a connection of its own; when the daemon answers 101 the two
// connections are joined byte for byte, and a half-close on either side is
// passed on, so a client that closes stdin still reads the exec's output. Any
// other answer is relayed as a plain response.
func (ep *endpoint) forwardUpgrade(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeError(w, http.StatusInternalServerError, "gpuworks sandbox: connection cannot be upgraded")
		return
	}
	up, err := ep.upstream.dial(r.Context())
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	out := r.Clone(r.Context())
	out.Host = upstreamHost
	out.URL.Host = upstreamHost
	out.RequestURI = ""
	if err := out.Write(up); err != nil {
		up.Close()
		writeUpstreamError(w, err)
		return
	}
	upReader := bufio.NewReader(up)
	resp, err := http.ReadResponse(upReader, out)
	if err != nil {
		up.Close()
		writeUpstreamError(w, err)
		return
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer up.Close()
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	if !ep.trackSplice(client, up) {
		client.Close()
		up.Close()
		return
	}
	defer ep.untrackSplice(client, up)
	// The daemon's answer as it sent it (resp.Write would add a
	// Content-Length the daemon never sends on a 101).
	if _, err := fmt.Fprintf(buf, "HTTP/%d.%d %s\r\n", resp.ProtoMajor, resp.ProtoMinor, resp.Status); err != nil {
		return
	}
	if err := resp.Header.Write(buf); err != nil {
		return
	}
	if _, err := buf.WriteString("\r\n"); err != nil {
		return
	}
	if err := buf.Flush(); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	// Both readers hand over what they already buffered before reading on.
	go splice(up, buf.Reader, done)
	go splice(client, upReader, done)
	<-done
	<-done
}

// splice copies src to dst until src ends, then half-closes dst so the other
// side sees EOF while the reverse direction keeps flowing.
func splice(dst net.Conn, src io.Reader, done chan<- struct{}) {
	_, _ = io.Copy(dst, src)
	if cw, ok := dst.(closeWriter); ok {
		_ = cw.CloseWrite()
	} else {
		_ = dst.Close()
	}
	done <- struct{}{}
}
