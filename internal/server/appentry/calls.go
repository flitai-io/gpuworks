package appentry

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Apps calling apps (ADR 0148): an app calls another instance's declared
// API through the platform, at ${GPUWORKS_APPS_URL}/<instance name>/<path>
// on its node-local endpoint (ServeCall); an administrator or a tool does
// the same at /api/v1/apps/<instance name>/<path> (ServeAdminCall). Either
// way the platform authenticates the caller, checks that the target runs
// and declares an API covering the path and method, and forwards the
// request through the node tunnel without reading its body, with a signed
// identity saying who is calling.

// Limits of a call.
const (
	// CallDepthHeader counts the forwards a call has passed through. An app
	// that calls another app while serving a call copies it from the
	// request it serves to the request it makes.
	CallDepthHeader = "X-GPUWorks-Call-Depth"
	// MaxCallDepth is the most forwards one chain of calls may pass
	// through; a call that arrives with this depth is refused.
	MaxCallDepth = 4
	// CallBodyLimit bounds a call's request body.
	CallBodyLimit int64 = 32 << 20
	// CallsPerCaller bounds the calls one caller (an instance, an account)
	// has in flight at once.
	CallsPerCaller = 16
)

// callBodyLimit is CallBodyLimit; a variable so tests can shrink it.
var callBodyLimit = CallBodyLimit

// callHeaderTimeout bounds how long the target may take to send its
// response header; the body may then stream for as long as it takes. A
// variable so tests can shorten it.
var callHeaderTimeout = 120 * time.Second

// CallParties is what calls look up (apps.Service): an instance by name (a
// target) and by ID (the caller a gateway stream names), and what callers
// may address. Lookups are on every call's path: answered from memory once
// warm.
type CallParties interface {
	CallPartyByName(name string) (apps.CallParty, bool)
	CallPartyByID(id string) (apps.CallParty, bool)
	// RunParty is the instance a job run's endpoint acts as, for a stream
	// a node carried for the run (false once the run ended).
	RunParty(runID, nodeUUID string) (apps.CallParty, bool)
	Directory(ctx context.Context) ([]dto.AppDirectoryEntry, error)
}

// CallKeys derive each instance's apps token from the server's master
// secret: no secret is stored, and a new generation of the instance (a
// restart, a start, new content, a gateway key reset) has a new token.
type CallKeys struct{ root []byte }

// callDomain separates the token root from every other key the master
// secret derives.
const callDomain = "gpuworks app calls v1"

// CallTokenPrefix starts every apps token, so a leaked one is recognized.
const CallTokenPrefix = "gwapps_"

// NewCallKeys derives the token root from master (the server's master.key).
func NewCallKeys(master string) CallKeys {
	m := hmac.New(sha256.New, []byte(master))
	m.Write([]byte(callDomain))
	return CallKeys{root: m.Sum(nil)}
}

// Token is instance instanceID's apps token in generation generation:
// CallTokenPrefix + hex(HMAC-SHA256(root, "app-calls:<ID>:<generation>")).
// Empty without a root.
func (k CallKeys) Token(instanceID string, generation int64) string {
	if len(k.root) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, k.root)
	m.Write([]byte("app-calls:" + instanceID + ":" + strconv.FormatInt(generation, 10)))
	return CallTokenPrefix + hex.EncodeToString(m.Sum(nil))
}

// RunToken is job run runID's apps token: CallTokenPrefix +
// hex(HMAC-SHA256(root, "app-calls-run:<run ID>")). It works while the run
// has not ended (the run's party is gone after). Empty without a root.
func (k CallKeys) RunToken(runID string) string {
	if len(k.root) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, k.root)
	m.Write([]byte("app-calls-run:" + runID))
	return CallTokenPrefix + hex.EncodeToString(m.Sum(nil))
}

// callSlots bounds the calls in flight per caller.
type callSlots struct {
	mu       sync.Mutex
	inFlight map[string]int
}

func (c *callSlots) acquire(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight == nil {
		c.inFlight = map[string]int{}
	}
	if c.inFlight[key] >= CallsPerCaller {
		return false
	}
	c.inFlight[key]++
	return true
}

func (c *callSlots) release(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inFlight[key] <= 1 {
		delete(c.inFlight, key)
		return
	}
	c.inFlight[key]--
}

// caller is who a call is from.
type caller struct {
	// slot is the concurrency key; label names the caller in the log.
	slot, label string
	// identity signs the header the target gets.
	identity func(target apps.CallParty) string
	// admin says the call came over the console's origin, whose responses
	// must not run as the console's pages.
	admin bool
}

// callLog is what the access log line of a call records.
type callLog struct {
	caller, target, api string
}

// ServeCall serves a request an app made below /apps on its node-local
// endpoint (apps.Gateway): it authenticates the caller by the apps token of
// the instance whose endpoint the request came through, then lists what it
// may address (GET /apps/) or forwards the call.
func (s *Service) ServeCall(w http.ResponseWriter, r *http.Request, from apps.CallFrom) {
	info := &callLog{caller: "instance:" + from.InstanceID}
	rw := s.logCall(w, r, info)
	defer rw.done()
	if s.calls == nil {
		writeCallError(rw, http.StatusNotFound, messages.ErrorNotFound, "apps calling apps is not available", nil)
		return
	}
	self, ok := s.calls.CallPartyByID(from.InstanceID)
	if from.RunID != "" {
		self, ok = s.calls.RunParty(from.RunID, from.NodeUUID)
		info.caller = "run:" + from.RunID
	}
	presented, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	want := ""
	switch {
	case ok && self.RunID != "":
		want = s.callKeys.RunToken(self.RunID)
	case ok && self.NodeUUID == from.NodeUUID:
		want = s.callKeys.Token(self.ID, self.Generation)
	}
	if want == "" || !hmac.Equal([]byte(strings.TrimSpace(presented)), []byte(want)) {
		writeCallError(rw, http.StatusUnauthorized, messages.ErrorAppCallTokenInvalid, "missing or invalid apps token", nil)
		return
	}
	info.caller = "app:" + self.Name
	if !self.Calls {
		if slices.Contains(self.Ungranted, appspec.CapCalls) && (self.RunID == "" || self.DeclaresCalls) {
			writeCallError(rw, http.StatusForbidden, messages.ErrorAppGrantMissing,
				"app "+self.App+" was not granted calls", map[string]any{"app": self.App, "capability": appspec.CapCalls})
			return
		}
		writeCallError(rw, http.StatusForbidden, messages.ErrorAppCallNotPermitted,
			"instance "+self.Name+" does not declare x-gpuworks.calls", map[string]any{"name": self.Name})
		return
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), apps.AppsPathPrefix)
	if rest == "" || rest == "/" {
		s.serveDirectory(rw, r)
		return
	}
	s.forward(rw, r, rest, info, caller{
		slot: "ins:" + self.ID, label: info.caller,
		identity: func(t apps.CallParty) string { return s.appIdentityFor(self.App, self.Name, t.ID, t.Name) },
	})
}

// ServeAdminCall serves /api/v1/apps/<instance name>/<path> for user, whom
// the caller has authenticated as an administrator: rest is what follows
// /api/v1/apps, escaped. The target gets the user's identity.
func (s *Service) ServeAdminCall(w http.ResponseWriter, r *http.Request, user User, rest string) {
	info := &callLog{caller: "user:" + user.Username}
	rw := s.logCall(w, r, info)
	defer rw.done()
	if !s.adminCallAllowed(rw, user) {
		return
	}
	if rest == "" || rest == "/" {
		s.serveDirectory(rw, r)
		return
	}
	s.forward(rw, r, rest, info, caller{
		slot: "usr:" + strconv.FormatUint(uint64(user.ID), 10), label: info.caller, admin: true,
		identity: func(t apps.CallParty) string { return s.identityFor(user, t.ID, t.Name) },
	})
}

// ServeAdminDirectory answers /api/v1/apps for user, an authenticated
// administrator: what may be called, from the store alone (it reaches no
// node, unlike the calls ServeAdminCall forwards).
func (s *Service) ServeAdminDirectory(w http.ResponseWriter, r *http.Request, user User) {
	rw := s.logCall(w, r, &callLog{caller: "user:" + user.Username})
	defer rw.done()
	if !s.adminCallAllowed(rw, user) {
		return
	}
	s.serveDirectory(rw, r)
}

// adminCallAllowed refuses a call by an account that is not an
// administrator, or on a server whose apps cannot be called.
func (s *Service) adminCallAllowed(w http.ResponseWriter, user User) bool {
	if s.calls == nil {
		writeCallError(w, http.StatusNotFound, messages.ErrorNotFound, "apps calling apps is not available", nil)
		return false
	}
	if !user.admin() {
		writeCallError(w, http.StatusForbidden, messages.ErrorForbidden, "administrator role required", nil)
		return false
	}
	return true
}

// serveDirectory answers GET with what the caller may address.
func (s *Service) serveDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeCallError(w, http.StatusMethodNotAllowed, messages.ErrorAppCallMethodNotAllowed, "the directory takes GET only",
			map[string]any{"name": "", "api": "", "method": r.Method, "allowed": "GET, HEAD"})
		return
	}
	entries, err := s.calls.Directory(r.Context())
	if err != nil {
		s.log.Warn("app call directory", "err", err)
		writeCallError(w, http.StatusServiceUnavailable, messages.ErrorAppCallUnavailable, "the directory cannot be read now", nil)
		return
	}
	writeCallJSON(w, http.StatusOK, dto.NewList(entries))
}

// forward checks a call to <name><path> (rest, escaped) and forwards it.
func (s *Service) forward(w http.ResponseWriter, r *http.Request, rest string, info *callLog, c caller) {
	name, sub, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	sub = "/" + sub
	path, reason := cleanCallPath(sub)
	if !apps.ValidInstanceName(name) && reason == "" {
		reason = "name"
	}
	if reason != "" {
		writeCallError(w, http.StatusBadRequest, messages.ErrorAppCallPathInvalid, "the call's path is not a plain absolute path ("+reason+")",
			map[string]any{"reason": reason})
		return
	}
	info.target = name
	target, ok := s.calls.CallPartyByName(name)
	if !ok {
		writeCallError(w, http.StatusNotFound, messages.ErrorAppInstanceNameUnknown, "no app instance is named "+name, map[string]any{"name": name})
		return
	}
	api, ok := target.API(path)
	if !ok {
		writeCallError(w, http.StatusNotFound, messages.ErrorAppCallAPINotOffered, "instance "+name+" offers no API covering "+path,
			map[string]any{"name": name, "path": path})
		return
	}
	info.api = api.Name
	if !api.Allows(r.Method) {
		allowed := strings.Join(api.AllowedMethods(), ", ")
		w.Header().Set("Allow", allowed)
		writeCallError(w, http.StatusMethodNotAllowed, messages.ErrorAppCallMethodNotAllowed,
			"API "+api.Name+" of instance "+name+" does not take "+r.Method,
			map[string]any{"name": name, "api": api.Name, "method": r.Method, "allowed": allowed})
		return
	}
	if !target.Running {
		w.Header().Set("Retry-After", "5")
		writeCallError(w, http.StatusServiceUnavailable, messages.ErrorAppCallNotRunning, "instance "+name+" is not running",
			map[string]any{"name": name, "state": target.State})
		return
	}
	depth, _ := strconv.Atoi(strings.TrimSpace(r.Header.Get(CallDepthHeader)))
	if depth < 0 {
		depth = 0
	}
	if depth >= MaxCallDepth {
		writeCallError(w, http.StatusLoopDetected, messages.ErrorAppCallLoop, "the call has passed through as many forwards as a call may",
			map[string]any{"depth": depth, "max": MaxCallDepth})
		return
	}
	if r.ContentLength > callBodyLimit {
		writeCallError(w, http.StatusRequestEntityTooLarge, messages.ErrorAppCallBodyTooLarge, "the request body is too large",
			map[string]any{"limit": callBodyLimit})
		return
	}
	if !s.callSlots.acquire(c.slot) {
		w.Header().Set("Retry-After", "1")
		writeCallError(w, http.StatusTooManyRequests, messages.ErrorAppCallBusy, "too many calls in flight",
			map[string]any{"limit": CallsPerCaller})
		return
	}
	defer s.callSlots.release(c.slot)
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, callBodyLimit)
	}
	upstream := sub
	if base := target.BasePath(); base != "/" {
		upstream = base + sub
	}
	s.callProxy.serve(w, r, callTarget{party: target, path: upstream, identity: c.identity(target), depth: depth + 1, admin: c.admin})
}

// cleanCallPath decodes the escaped path of a call and returns it with ""
// as the reason, or why it is refused: an encoded slash or backslash (the
// path would mean one thing here and another to the app), a malformed
// escape, an empty segment (a double slash), or a "." or ".." segment. A
// trailing slash is kept.
func cleanCallPath(escaped string) (string, string) {
	lower := strings.ToLower(escaped)
	switch {
	case !strings.HasPrefix(escaped, "/"):
		return "", "relative"
	case strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(escaped, "\\"):
		return "", "encoded_separator"
	}
	decoded, err := url.PathUnescape(escaped)
	if err != nil {
		return "", "escape"
	}
	segments := strings.Split(decoded[1:], "/")
	for i, seg := range segments {
		switch {
		case seg == "" && i < len(segments)-1:
			return "", "empty_segment"
		case seg == "." || seg == "..":
			return "", "dot_segment"
		}
	}
	return decoded, ""
}

// writeCallError answers in the management API's error shape: the English
// text, the stable code and its params.
func writeCallError(w http.ResponseWriter, status int, code, message string, params map[string]any) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	messages.WriteHTTPError(w, status, messages.NewProductError(code, message, params))
}

func writeCallJSON(w http.ResponseWriter, status int, v any) {
	raw, _ := json.Marshal(v)
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// loggedCall is a call's response writer and its access log line.
type loggedCall struct {
	*statusWriter
	done func()
}

// logCall records one line per call when done is called: the caller, the
// target, the API, the method, the status, the size and the duration —
// never the query, a body or a header (the token is in one).
func (s *Service) logCall(w http.ResponseWriter, r *http.Request, info *callLog) loggedCall {
	started := time.Now()
	rw := &statusWriter{ResponseWriter: w}
	return loggedCall{statusWriter: rw, done: func() {
		s.log.Info("app call", "caller", info.caller, "target", info.target, "api", info.api, "method", r.Method,
			"status", rw.statusCode(), "bytes", rw.bytes, "duration_ms", time.Since(started).Seconds()*1000)
	}}
}
