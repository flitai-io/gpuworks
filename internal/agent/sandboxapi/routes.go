package sandboxapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
)

// The allowlist. Everything else is answered 403 in Docker's error shape.
//
//	GET|HEAD /_ping                      GET  /version
//	GET  /images/{name}/json             POST /images/create (pulled by the node)
//	POST /containers/create (rewritten)  GET  /containers/json (own containers only)
//	GET  /containers/{id}/json           POST /containers/{id}/start|stop|wait|resize|exec
//	GET  /containers/{id}/logs           GET|HEAD|PUT /containers/{id}/archive
//	DELETE /containers/{id}
//	POST /exec/{id}/start (101 upgrade)  GET /exec/{id}/json    POST /exec/{id}/resize
//
// Any path may carry the client's /v1.NN API version prefix, which is kept
// when the call is forwarded.

var versionPrefix = regexp.MustCompile(`^(/v[0-9]+\.[0-9]+)(/.*)$`)

// objectRef is a container name or (short) ID, or an exec ID: one path
// segment, never "." or "..".
var objectRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// imageRefSegment is one '/'-separated part of an image reference.
var imageRefSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@+-]{0,255}$`)

// maxRequestBody bounds the JSON bodies the endpoint reads to rewrite.
const maxRequestBody = 1 << 20

// containerActions maps the allowed calls on /containers/{id}[/action] to
// their methods; "" is the container itself.
var containerActions = map[string][]string{
	"":        {http.MethodDelete},
	"json":    {http.MethodGet},
	"start":   {http.MethodPost},
	"stop":    {http.MethodPost},
	"wait":    {http.MethodPost},
	"resize":  {http.MethodPost},
	"logs":    {http.MethodGet},
	"archive": {http.MethodGet, http.MethodHead, http.MethodPut},
	"exec":    {http.MethodPost},
}

var execActions = map[string][]string{
	"start":  {http.MethodPost},
	"json":   {http.MethodGet},
	"resize": {http.MethodPost},
}

func splitVersion(p string) (prefix, rest string) {
	if m := versionPrefix.FindStringSubmatch(p); m != nil {
		return m[1], m[2]
	}
	return "", p
}

func methodAllowed(allowed []string, m string) bool {
	for _, a := range allowed {
		if a == m {
			return true
		}
	}
	return false
}

func (ep *endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix, path := splitVersion(r.URL.Path)
	segs := strings.Split(strings.Trim(path, "/"), "/")
	m := r.Method
	switch {
	case path == "/_ping" && (m == http.MethodGet || m == http.MethodHead),
		path == "/version" && m == http.MethodGet:
		ep.forward(w, r)
	case path == "/images/create" && m == http.MethodPost:
		ep.pullImage(w, r)
	case m == http.MethodGet && len(segs) >= 3 && segs[0] == "images" && segs[len(segs)-1] == "json":
		if !validImageRef(segs[1 : len(segs)-1]) {
			writeError(w, http.StatusBadRequest, "invalid reference format")
			return
		}
		ep.forward(w, r)
	case path == "/containers/create" && m == http.MethodPost:
		ep.createContainer(w, r)
	case path == "/containers/json" && m == http.MethodGet:
		ep.listContainers(w, r)
	case segs[0] == "containers" && (len(segs) == 2 || len(segs) == 3):
		action := ""
		if len(segs) == 3 {
			action = segs[2]
		}
		allowed, ok := containerActions[action]
		if !ok || !methodAllowed(allowed, m) {
			ep.deny(w, r)
			return
		}
		ep.containerCall(w, r, prefix, segs[1], action)
	case segs[0] == "exec" && len(segs) == 3:
		allowed, ok := execActions[segs[2]]
		if !ok || !methodAllowed(allowed, m) {
			ep.deny(w, r)
			return
		}
		ep.execCall(w, r, prefix, segs[1], segs[2])
	default:
		ep.deny(w, r)
	}
}

func validImageRef(segs []string) bool {
	for _, s := range segs {
		if !imageRefSegment.MatchString(s) {
			return false
		}
	}
	return true
}

func (ep *endpoint) deny(w http.ResponseWriter, r *http.Request) {
	ep.log.Info("sandbox call denied", "method", r.Method, "path", r.URL.Path)
	writeError(w, http.StatusForbidden, "gpuworks sandbox: %s %s is not allowed", r.Method, r.URL.Path)
}

// forward passes the request to the daemon as it is now (path possibly
// rewritten), streaming the answer back; an upgrade is spliced through.
func (ep *endpoint) forward(w http.ResponseWriter, r *http.Request) {
	if isUpgrade(r) {
		ep.forwardUpgrade(w, r)
		return
	}
	ep.proxy.ServeHTTP(w, r)
}

func setPath(r *http.Request, p string) {
	r.URL.Path = p
	r.URL.RawPath = ""
}

// owned inspects a container and reports its full ID when it carries this
// instance's label. Another instance's container, or anyone else's, reads as
// not existing: the app learns nothing about it.
func (ep *endpoint) owned(ctx context.Context, w http.ResponseWriter, ref string) (string, bool) {
	if !objectRef.MatchString(ref) {
		writeError(w, http.StatusNotFound, "No such container: %s", ref)
		return "", false
	}
	fullID, owner, err := ep.upstream.containerOwner(ctx, ref)
	if err != nil {
		writeUpstreamError(w, err)
		return "", false
	}
	if owner != ep.id {
		ep.log.Info("sandbox call on a foreign container denied", "container", ref)
		writeError(w, http.StatusNotFound, "No such container: %s", ref)
		return "", false
	}
	return fullID, true
}

func (ep *endpoint) containerCall(w http.ResponseWriter, r *http.Request, prefix, ref, action string) {
	fullID, ok := ep.owned(r.Context(), w, ref)
	if !ok {
		return
	}
	p := prefix + "/containers/" + fullID
	if action != "" {
		p += "/" + action
	}
	setPath(r, p)
	switch {
	case action == "exec":
		ep.createExec(w, r, fullID)
	case r.Method == http.MethodDelete:
		ep.forward(w, r)
		ep.forgetContainer(fullID)
		ep.invalidateStatus()
	default:
		ep.forward(w, r)
	}
}

func (ep *endpoint) execCall(w http.ResponseWriter, r *http.Request, prefix, execID, action string) {
	if !objectRef.MatchString(execID) {
		writeError(w, http.StatusNotFound, "No such exec instance: %s", execID)
		return
	}
	if _, ok := ep.execOwner(execID); !ok {
		// Not created through this endpoint since it started (an agent
		// restart forgets): ask the daemon whose exec it is.
		cid, err := ep.upstream.execContainer(r.Context(), execID)
		if err != nil {
			writeUpstreamError(w, err)
			return
		}
		_, owner, err := ep.upstream.containerOwner(r.Context(), cid)
		if err != nil && statusOf(err) != http.StatusNotFound {
			writeUpstreamError(w, err)
			return
		}
		if err != nil || owner != ep.id {
			ep.log.Info("sandbox call on a foreign exec denied", "exec", execID)
			writeError(w, http.StatusNotFound, "No such exec instance: %s", execID)
			return
		}
		ep.rememberExec(execID, cid)
	}
	setPath(r, prefix+"/exec/"+execID+"/"+action)
	ep.forward(w, r)
}

// createExec refuses a privileged exec and remembers which container the new
// exec belongs to.
func (ep *endpoint) createExec(w http.ResponseWriter, r *http.Request, containerID string) {
	body, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	if v, _ := body["Privileged"].(bool); v {
		writeError(w, http.StatusForbidden, "gpuworks sandbox: privileged exec is not allowed")
		return
	}
	status, raw := ep.relay(w, r, body)
	if status == http.StatusCreated {
		var created struct {
			ID string `json:"Id"`
		}
		if json.Unmarshal(raw, &created) == nil && created.ID != "" {
			ep.rememberExec(created.ID, containerID)
		}
	}
}

// listContainers adds this instance's label to the client's filters (labels
// filters are ANDed), so the list holds only its own containers.
func (ep *endpoint) listContainers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filters := map[string][]string{}
	if raw := q.Get("filters"); raw != "" {
		var loose map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &loose); err != nil {
			writeError(w, http.StatusBadRequest, "invalid filter: %v", err)
			return
		}
		for k, v := range loose {
			vals, err := filterValues(v)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid filter '%s'", k)
				return
			}
			filters[k] = vals
		}
	}
	filters["label"] = append(filters["label"], proto.SandboxLabel+"="+ep.id)
	enc, _ := json.Marshal(filters)
	q.Set("filters", string(enc))
	r.URL.RawQuery = q.Encode()
	ep.forward(w, r)
}

// filterValues accepts both filter encodings Docker does: ["a","b"] and the
// legacy {"a":true,"b":true}.
func filterValues(raw json.RawMessage) ([]string, error) {
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var set map[string]bool
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	for k, v := range set {
		if v {
			list = append(list, k)
		}
	}
	return list, nil
}

// readJSONBody reads a JSON object request body; an empty body is an empty
// object.
func readJSONBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: %v", err)
		return nil, false
	}
	if len(raw) > maxRequestBody {
		writeError(w, http.StatusRequestEntityTooLarge, "gpuworks sandbox: request body too large")
		return nil, false
	}
	body := map[string]any{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return body, true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return nil, false
	}
	return body, true
}

// relay sends a rewritten JSON body to the daemon at the request's (possibly
// rewritten) path and query, copies the answer to the client and returns it.
func (ep *endpoint) relay(w http.ResponseWriter, r *http.Request, body map[string]any) (int, []byte) {
	return ep.relayContext(r.Context(), w, r, body)
}

// relayContext is relay with the upstream request bound to ctx instead of the
// caller's request.
func (ep *endpoint) relayContext(ctx context.Context, w http.ResponseWriter, r *http.Request, body map[string]any) (int, []byte) {
	raw, err := json.Marshal(body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode request: %v", err)
		return 0, nil
	}
	target := *r.URL
	target.Scheme, target.Host = "http", upstreamHost
	req, err := http.NewRequestWithContext(ctx, r.Method, target.String(), bytes.NewReader(raw))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build request: %v", err)
		return 0, nil
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := ep.upstream.client.Do(req)
	if err != nil {
		writeUpstreamError(w, err)
		return 0, nil
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		writeUpstreamError(w, err)
		return 0, nil
	}
	for k, vs := range resp.Header {
		if k == "Content-Length" {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(out)
	return resp.StatusCode, out
}
