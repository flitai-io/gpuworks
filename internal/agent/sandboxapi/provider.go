// Package sandboxapi gives an app instance a restricted Docker API endpoint
// for its code-execution sandboxes. Each instance gets its own unix socket
// under <state dir>/sandbox/<id>/docker.sock, or, when that path is longer
// than a unix socket path may be, in a short private directory of this
// agent's (socketpath.go); the directory, not the socket, is bound into the
// app container at proto.SandboxSocketDir so an endpoint started anew is
// still reached.
//
// The endpoint forwards an allowlist of Docker API calls to the local daemon:
// the calls an evaluation sandbox was observed to make (the list is in
// routes.go). Container creation is rewritten: no privileges, devices,
// host mounts or host namespaces, resource limits capped, and every container
// labelled with the instance so the endpoint sees, and lets the app touch,
// only its own containers. Image pulls are taken over by the node's puller
// and its pull settings. The ownership check and the call it admits are two
// daemon requests, not one atomic step; the check resolves the container's
// full ID and the call names that ID, so the call reaches the container that
// was checked or, when the app removed it meanwhile, none.
package sandboxapi

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// SocketName is the socket file inside an instance's sandbox directory.
const SocketName = "docker.sock"

// Provider runs the sandbox endpoints of the app instances on this node.
type Provider interface {
	// Start listens on <state dir>/sandbox/<id>/docker.sock (or in a short
	// private directory when that path is too long for a socket) and returns
	// the socket's directory, to be bound to proto.SandboxSocketDir in the
	// app container.
	// Starting a running endpoint again only replaces its limits.
	Start(id string, limits *proto.SandboxLimits) (hostDir string, err error)
	// Stop closes the endpoint and removes every sandbox container of the
	// instance, and its socket's directory when that is a short private
	// one. It is safe for an instance that was never started.
	Stop(id string) error
	// Status reports the endpoint and the instance's live sandbox containers.
	// It never waits on the daemon: the counts are refreshed in the background.
	Status(id string) proto.AppSandboxStatus
	// Reclaim removes sandbox containers (and leftover sandbox directories) of
	// instances that are neither in keep nor started here. The agent calls it
	// at start and on every full desired state.
	Reclaim(ctx context.Context, keep map[string]bool) error
}

// ImagePuller pulls an image the way the node pulls any image: through its
// pull settings and sources. When Pull returns nil, ref must resolve locally
// under the name the app asked for (a pull from another source is tagged as
// ref). progress receives the runtime's progress lines, never after Pull
// returns.
type ImagePuller interface {
	Pull(ctx context.Context, ref string, progress func(line string)) error
}

// DefaultLimits apply when the desired state carries no limits, and per field
// when a limit is zero.
var DefaultLimits = proto.SandboxLimits{
	MemoryBytes:   4 << 30,
	NanoCPUs:      2e9,
	PidsLimit:     1024,
	MaxContainers: 8,
}

// statusTTL bounds how often an instance's container list and memory are read
// from the daemon; the server wants a report at most every 30 s.
const statusTTL = 15 * time.Second

// upstreamTimeout bounds the endpoint's own calls to the daemon (inspect, list,
// create, remove); forwarded calls are bounded by the app's request instead.
const upstreamTimeout = 2 * time.Minute

// createTimeout bounds a container create, which a loaded daemon can take
// minutes to finish (2.5 min seen on a busy node).
const createTimeout = 10 * time.Minute

var instanceIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

type provider struct {
	dir string
	// agent is this agent's state directory as an absolute path: labelled
	// on every sandbox container (runtime.LabelStateDir) so that Reclaim
	// leaves alone the sandboxes of another agent sharing the daemon.
	agent    string
	upstream *upstream
	puller   ImagePuller
	log      *slog.Logger

	mu        sync.Mutex
	endpoints map[string]*endpoint
}

// New returns a Provider whose sockets live under stateDir/sandbox and whose
// upstream is the Docker daemon socket at upstream (docker.LocalSocket()).
func New(stateDir string, upstream string, puller ImagePuller, log *slog.Logger) Provider {
	if log == nil {
		log = slog.Default()
	}
	agent := stateDir
	if abs, err := filepath.Abs(stateDir); err == nil && stateDir != "" {
		agent = abs
	}
	return &provider{
		dir:       filepath.Join(stateDir, "sandbox"),
		agent:     agent,
		upstream:  newUpstream(upstream),
		puller:    puller,
		log:       log.With("component", "sandboxapi"),
		endpoints: map[string]*endpoint{},
	}
}

func effectiveLimits(l *proto.SandboxLimits) proto.SandboxLimits {
	out := DefaultLimits
	if l == nil {
		return out
	}
	if l.MemoryBytes > 0 {
		out.MemoryBytes = l.MemoryBytes
	}
	if l.NanoCPUs > 0 {
		out.NanoCPUs = l.NanoCPUs
	}
	if l.PidsLimit > 0 {
		out.PidsLimit = l.PidsLimit
	}
	if l.MaxContainers > 0 {
		out.MaxContainers = l.MaxContainers
	}
	return out
}

func (p *provider) Start(id string, limits *proto.SandboxLimits) (string, error) {
	if !instanceIDPattern.MatchString(id) {
		return "", fmt.Errorf("sandbox: invalid instance id %q", id)
	}
	if p.upstream.socket == "" {
		return "", errors.New("sandbox: no local Docker daemon socket")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ep, ok := p.endpoints[id]; ok {
		ep.setLimits(effectiveLimits(limits))
		return ep.hostDir, nil
	}
	dir, err := p.socketDir(id)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("sandbox: %w", err)
	}
	// The directory is bound into a container that may run as any user.
	if err := os.Chmod(dir, 0o755); err != nil {
		return "", fmt.Errorf("sandbox: %w", err)
	}
	sock := filepath.Join(dir, SocketName)
	if err := removeStaleSocket(sock); err != nil {
		return "", err
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return "", fmt.Errorf("sandbox: listen %s: %w", sock, err)
	}
	if err := os.Chmod(sock, 0o666); err != nil {
		ln.Close()
		return "", fmt.Errorf("sandbox: %w", err)
	}
	ep := newEndpoint(id, effectiveLimits(limits), p.upstream, p.puller, p.log.With("app_instance", id))
	ep.agent, ep.hostDir = p.agent, dir
	ep.serve(ln)
	p.endpoints[id] = ep
	p.log.Info("sandbox endpoint started", "app_instance", id, "socket", sock)
	return dir, nil
}

// removeStaleSocket clears the socket a previous agent left behind; anything
// else at that path is not ours to delete.
func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sandbox: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("sandbox: %s exists and is not a socket", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("sandbox: %w", err)
	}
	return nil
}

func (p *provider) Stop(id string) error {
	if !instanceIDPattern.MatchString(id) {
		return fmt.Errorf("sandbox: invalid instance id %q", id)
	}
	p.mu.Lock()
	ep := p.endpoints[id]
	delete(p.endpoints, id)
	p.mu.Unlock()
	var errs []error
	if ep != nil {
		ep.close()
		// Keep the directory under the state directory: an endpoint started
		// anew appears in the same one.
		if err := os.Remove(filepath.Join(ep.hostDir, SocketName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		p.log.Info("sandbox endpoint stopped", "app_instance", id)
	}
	// A short private directory goes with the instance's container, which
	// is gone when Stop is called. Under the lock: a Start meanwhile must
	// not find its private directory removed under it.
	p.mu.Lock()
	if _, started := p.endpoints[id]; !started {
		if err := p.removeShortDirsLocked(func(name string) bool { return name == shortName(id) }); err != nil {
			errs = append(errs, err)
		}
	}
	p.mu.Unlock()
	if p.upstream.socket != "" {
		ctx, cancel := context.WithTimeout(context.Background(), upstreamTimeout)
		defer cancel()
		if err := p.removeContainers(ctx, func(owner, _ string) bool { return owner == id }); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (p *provider) Status(id string) proto.AppSandboxStatus {
	p.mu.Lock()
	ep := p.endpoints[id]
	p.mu.Unlock()
	if ep == nil {
		return proto.AppSandboxStatus{Reason: "sandbox endpoint not started"}
	}
	return ep.status()
}

func (p *provider) Reclaim(ctx context.Context, keep map[string]bool) error {
	p.mu.Lock()
	running := make(map[string]bool, len(p.endpoints))
	for id := range p.endpoints {
		running[id] = true
	}
	p.mu.Unlock()
	stale := func(owner string) bool { return !keep[owner] && !running[owner] }
	// Another agent sharing the daemon keeps instances this one does not
	// know: its labelled sandboxes are not this agent's to reclaim.
	staleHere := func(owner, agent string) bool { return stale(owner) && (agent == "" || agent == p.agent) }
	var errs []error
	if p.upstream.socket != "" {
		if err := p.removeContainers(ctx, staleHere); err != nil {
			errs = append(errs, err)
		}
	}
	entries, err := os.ReadDir(p.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range entries {
		if e.IsDir() && instanceIDPattern.MatchString(e.Name()) && stale(e.Name()) {
			if err := os.RemoveAll(filepath.Join(p.dir, e.Name())); err != nil {
				errs = append(errs, err)
			}
		}
	}
	p.mu.Lock()
	live := map[string]bool{}
	for id := range keep {
		live[shortName(id)] = true
	}
	for id := range p.endpoints {
		live[shortName(id)] = true
	}
	if err := p.removeShortDirsLocked(func(name string) bool { return !live[name] }); err != nil {
		errs = append(errs, err)
	}
	p.mu.Unlock()
	return errors.Join(errs...)
}

// removeContainers force-removes, with their anonymous volumes, the sandbox
// containers match takes, by the instance (owner) and the agent
// (runtime.LabelStateDir) they are labelled with.
func (p *provider) removeContainers(ctx context.Context, match func(owner, agent string) bool) error {
	list, err := p.upstream.listSandbox(ctx, "")
	if err != nil {
		return fmt.Errorf("sandbox: list containers: %w", err)
	}
	var errs []error
	for _, c := range list {
		owner := c.Labels[proto.SandboxLabel]
		if !match(owner, c.Labels[runtime.LabelStateDir]) {
			continue
		}
		if err := p.upstream.remove(ctx, c.ID); err != nil {
			errs = append(errs, fmt.Errorf("sandbox: remove container %s of %s: %w", shortID(c.ID), owner, err))
			continue
		}
		p.log.Info("sandbox container removed", "app_instance", owner, "container", shortID(c.ID))
	}
	return errors.Join(errs...)
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second}
}
