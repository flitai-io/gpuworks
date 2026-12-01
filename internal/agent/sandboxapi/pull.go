package sandboxapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
)

// pullImage answers POST /images/create by pulling through the node's puller
// (its pull settings and sources) instead of the daemon, and replies the way
// the daemon does: a stream of JSON progress messages ending in a status line,
// or, once the stream has begun, an error message in it. A failure before any
// progress is a plain Docker error.
func (ep *endpoint) pullImage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("fromSrc") != "" {
		ep.deny(w, r)
		return
	}
	ref, ok := pullRef(q.Get("fromImage"), q.Get("tag"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid reference format")
		return
	}
	if ep.puller == nil {
		writeError(w, http.StatusServiceUnavailable, "gpuworks sandbox: image pulls are not available on this node")
		return
	}
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	started := false
	begin := func() {
		if started {
			return
		}
		started = true
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	}
	var mu sync.Mutex
	emit := func(msg map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		begin()
		_ = enc.Encode(msg)
		if flusher != nil {
			flusher.Flush()
		}
	}
	ep.log.Info("sandbox image pull", "image", ref)
	err := ep.puller.Pull(r.Context(), ref, func(line string) {
		if line = strings.TrimSpace(line); line != "" {
			emit(map[string]any{"status": line})
		}
	})
	if err != nil {
		ep.log.Warn("sandbox image pull failed", "image", ref, "err", err)
		msg := "pull " + ref + ": " + err.Error()
		if !started {
			writeError(w, http.StatusInternalServerError, "%s", msg)
			return
		}
		emit(map[string]any{"errorDetail": map[string]string{"message": msg}, "error": msg})
		return
	}
	emit(map[string]any{"status": "Status: Downloaded newer image for " + ref})
}

// pullRef assembles the reference Docker would pull for fromImage and tag; tag
// may also be a digest. No tag means latest (as the Docker clients send it;
// the daemon's "all tags" is not offered).
func pullRef(fromImage, tag string) (string, bool) {
	if fromImage == "" || strings.ContainsAny(fromImage, " \t\n") || !validImageRef(strings.Split(fromImage, "/")) {
		return "", false
	}
	last := fromImage[strings.LastIndex(fromImage, "/")+1:]
	hasTag := strings.Contains(last, ":") || strings.Contains(fromImage, "@")
	switch {
	case tag == "" && hasTag:
		return fromImage, true
	case tag == "":
		return fromImage + ":latest", true
	case hasTag:
		return "", false
	case strings.Contains(tag, ":"):
		return fromImage + "@" + tag, true
	default:
		return fromImage + ":" + tag, true
	}
}
