package cubesandbox

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"gpuworks.ai/cloud-agent/internal/storagekind"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

// Config supplies only public SDK endpoints. Secret must persist across plugin
// restarts because it derives stable per-workspace Gateway credentials.
type Config struct {
	SDK         sdk.Config
	Secret      string
	GatewayPort int
	// Exact template IDs approved for the explicitly patched Hermes small-context runtime.
	HermesCompatibilityTemplates map[string]string
}
type Client struct {
	sdk         *sdk.Client
	cfg         Config
	mu          sync.Mutex
	active      map[string]int
	credentials map[string]string
	handles     map[string]*sdk.Sandbox
}

func New(cfg Config) (*Client, error) {
	if len(cfg.Secret) < 32 {
		return nil, errors.New("CubeSandbox provider secret must contain at least 32 bytes")
	}
	endpoint, err := url.Parse(cfg.SDK.APIURL)
	if err != nil || endpoint.Host == "" || endpoint.User != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, errors.New("CubeSandbox public API URL must be an absolute HTTP(S) URL without credentials")
	}
	if cfg.SDK.ProxyPortHTTP == 0 {
		cfg.SDK.ProxyPortHTTP = 80
	}
	if cfg.SDK.ProxyScheme == "" {
		cfg.SDK.ProxyScheme = "http"
		if cfg.SDK.ProxyPortHTTP == 443 {
			cfg.SDK.ProxyScheme = "https"
		}
	}
	if cfg.GatewayPort == 0 {
		cfg.GatewayPort = 18789
	}
	// CubeSandbox Create waits for cold VM startup before persisting its spec.
	// The SDK's 30-second default can cancel an already allocated VM before that
	// record becomes discoverable. Allow a bounded cold-start interval; an error
	// still requires reconciliation and never authorizes repeating allocation.
	if cfg.SDK.RequestTimeout <= 0 {
		cfg.SDK.RequestTimeout = 3 * time.Minute
	}
	return &Client{sdk: sdk.NewClient(cfg.SDK), cfg: cfg, active: make(map[string]int), credentials: make(map[string]string), handles: make(map[string]*sdk.Sandbox)}, nil
}
func (c *Client) Close() error { return c.sdk.Close() }
func (c *Client) token(scope Scope) string {
	h := hmac.New(sha256.New, []byte(c.cfg.Secret))
	h.Write([]byte(scope.OwnerID + "\x00" + scope.WorkspaceID))
	return hex.EncodeToString(h.Sum(nil))
}
func validate(scope Scope) error {
	if scope.WorkspaceID == "" || scope.OwnerID == "" {
		return errors.New("workspace and owner are required")
	}
	return nil
}
func (c *Client) view(info sdk.SandboxInfo) Sandbox {
	c.mu.Lock()
	active := c.active[info.SandboxID] > 0
	traffic := c.credentials[info.SandboxID]
	c.mu.Unlock()
	scope := Scope{WorkspaceID: info.Metadata["workspace_id"], OwnerID: info.Metadata["owner_id"]}
	domain := info.Domain
	if domain == "" {
		domain = c.cfg.SDK.SandboxDomain
	}
	if domain == "" {
		domain = "cube.app"
	}
	scheme := c.cfg.SDK.ProxyScheme
	if scheme == "" {
		scheme = "http"
	}
	kind := info.Metadata["agent_kind"]
	if kind == "" {
		kind = "openclaw"
	}
	port := c.cfg.GatewayPort
	if kind == "hermes" {
		port = 8642
	}
	host := fmt.Sprintf("%d-%s.%s", port, info.SandboxID, domain)
	if port := c.cfg.SDK.ProxyPortHTTP; port != 0 && port != 80 && port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return Sandbox{AgentKind: kind, StorageKind: storagekind.Observed(info.Metadata["storage_kind"]), ID: info.SandboxID, WorkspaceID: scope.WorkspaceID, OwnerID: scope.OwnerID, OperationID: info.Metadata["operation_id"], VolumeID: info.Metadata["volume_id"], State: info.State, Known: true, Running: info.State == "running", TaskActive: active, GatewayURL: scheme + "://" + host, GatewayToken: c.token(scope), TrafficToken: traffic}
}
func (c *Client) find(ctx context.Context, scope Scope, id, operation string) (Sandbox, error) {
	if err := validate(scope); err != nil {
		return Sandbox{}, err
	}
	// List is deliberately used instead of Connect: observation must never wake a
	// paused sandbox. Standard metadata ownership is checked before data access.
	all, err := c.sdk.List(ctx)
	if err != nil {
		return Sandbox{}, err
	}
	var found *Sandbox
	for _, info := range all {
		if id != "" && info.SandboxID != id {
			continue
		}
		if operation != "" && info.Metadata["operation_id"] != operation {
			continue
		}
		if info.Metadata["workspace_id"] != scope.WorkspaceID || info.Metadata["owner_id"] != scope.OwnerID {
			if id != "" {
				return Sandbox{}, errors.New("sandbox ownership mismatch")
			}
			continue
		}
		v := c.view(info)
		if found != nil {
			return Sandbox{}, errors.New("multiple sandbox resources match operation; preserve for reconciliation")
		}
		found = &v
	}
	if found == nil {
		return Sandbox{}, nil
	}
	return *found, nil
}
func (c *Client) Observe(ctx context.Context, s Scope, id string) (Sandbox, error) {
	return c.find(ctx, s, id, "")
}
func (c *Client) cache(sb *sdk.Sandbox) {
	c.mu.Lock()
	c.credentials[sb.SandboxID] = sb.TrafficAccessToken
	c.handles[sb.SandboxID] = sb
	c.mu.Unlock()
}
func (c *Client) Access(ctx context.Context, s Scope, id string) (Sandbox, error) {
	sb, err := c.connect(ctx, s, id)
	if err != nil {
		return Sandbox{}, err
	}
	info, err := sb.GetInfo(ctx)
	if err != nil {
		return Sandbox{}, err
	}
	return c.view(*info), nil
}

func (c *Client) Reconcile(ctx context.Context, s Scope, operation string) (Sandbox, error) {
	if operation == "" {
		return Sandbox{}, errors.New("operation ID required")
	}
	return c.find(ctx, s, "", operation)
}
func (c *Client) Create(ctx context.Context, r CreateRequest) (Sandbox, error) {
	if err := validate(r.Scope); err != nil {
		return Sandbox{}, notCreated(err)
	}
	if r.OperationID == "" || r.TemplateID == "" {
		return Sandbox{}, notCreated(errors.New("operation and template are required"))
	}
	if r.Deployment.AgentKind == "" {
		r.Deployment.AgentKind = "openclaw"
	}
	if r.Deployment.AgentKind != "openclaw" && r.Deployment.AgentKind != "hermes" {
		return Sandbox{}, notCreated(errors.New("unsupported agent kind"))
	}
	storage, err := storagekind.Normalize(r.Deployment.AgentKind, r.StorageKind)
	if err != nil {
		return Sandbox{}, notCreated(err)
	}
	r.StorageKind = storage
	if r.Deployment.AgentKind == "hermes" && r.Deployment.ContextWindow < 64000 && !lowerDigest(c.cfg.HermesCompatibilityTemplates[r.TemplateID]) {
		return Sandbox{}, notCreated(errors.New("Hermes v0.22.6 requires at least 64000 context tokens; deployment remains unchanged"))
	}
	if r.Deployment.AgentKind == "hermes" && (r.Deployment.ContextWindow < 16384 || !lowerDigest(c.cfg.HermesCompatibilityTemplates[r.TemplateID])) {
		return Sandbox{}, notCreated(errors.New("managed Hermes template requires an approved compatibility bundle and at least 16384 context tokens"))
	}
	prior, err := c.Reconcile(ctx, r.Scope, r.OperationID)
	if err != nil {
		return prior, &UnknownOutcomeError{OperationID: r.OperationID, Err: err}
	}
	if !prior.Known && r.ExistingSandboxID != "" && r.StorageKind == storagekind.RootfsPause {
		return Sandbox{}, errors.New("bound rootfs sandbox is unavailable; preserve its identity and Pause snapshot, never create an empty replacement")
	}
	if r.AllowGatewayReuse && (!prior.Known || r.StorageKind != storagekind.RootfsPause || r.Deployment.AgentKind != "hermes" || r.ExistingSandboxID == "" || prior.ID != r.ExistingSandboxID || prior.OperationID != r.OperationID || r.Deployment.InstanceEpoch == "" || r.GatewayReuseUntil <= time.Now().Unix()) {
		return prior, errors.New("Gateway reuse requires a known bound Hermes rootfs sandbox, model epoch and unexpired credential")
	}
	if prior.Known {
		if r.ExistingSandboxID != "" && prior.ID != r.ExistingSandboxID {
			return prior, errors.New("existing sandbox identity mismatch; resource retained")
		}
		if err := ValidateStorageBinding(prior, r.Deployment.AgentKind, r.StorageKind); err != nil {
			return prior, err
		}
		if prior.AgentKind != r.Deployment.AgentKind {
			return prior, errors.New("sandbox agent kind is immutable")
		}
		sb, err := c.sdk.Connect(ctx, prior.ID)
		if err != nil {
			return prior, err
		}
		if err = c.configure(ctx, sb, r); err != nil {
			return prior, err
		}
		info, err := sb.GetInfo(ctx)
		if err != nil {
			return prior, err
		}
		v := c.view(*info)
		c.cache(sb)
		v.TrafficToken = sb.TrafficAccessToken
		return v, nil
	}
	if r.StorageKind == storagekind.PVC && r.VolumeID != "" {
		h := hmac.New(sha256.New, []byte(c.cfg.Secret))
		h.Write([]byte(r.OwnerID + "\x00" + r.WorkspaceID + "\x00" + r.VolumeID))
		r.VolumeID = "cloud-" + hex.EncodeToString(h.Sum(nil))
		if err := c.ensureVolume(ctx, r.VolumeID); err != nil {
			return Sandbox{}, notCreated(err)
		}
	}
	if r.StorageKind == storagekind.RootfsPause {
		r.VolumeID = ""
	}
	timeout := sdk.NeverTimeout
	opts := sdk.CreateOptions{TemplateID: r.TemplateID, Timeout: &timeout, Metadata: map[string]string{"workspace_id": r.WorkspaceID, "owner_id": r.OwnerID, "operation_id": r.OperationID, "volume_id": r.VolumeID, "agent_kind": r.Deployment.AgentKind, "storage_kind": r.StorageKind}, Extra: map[string]any{"lifecycle": map[string]any{"on_timeout": "pause", "auto_resume": false}}}
	if r.StorageKind == storagekind.PVC && r.VolumeID != "" {
		root := "/root/.openclaw"
		if r.Deployment.AgentKind == "hermes" {
			root = "/root/.hermes"
		}
		opts.VolumeMounts = []sdk.VolumeMount{{Name: r.VolumeID, Path: root}}
	}
	sb, err := c.sdk.Create(ctx, opts)
	if err != nil {
		var api *sdk.APIError
		if errors.As(err, &api) && (api.StatusCode == 400 || api.StatusCode == 401 || api.StatusCode == 403 || api.StatusCode == 404 || api.StatusCode == 422) {
			return Sandbox{}, notCreated(err)
		}
		return Sandbox{}, &UnknownOutcomeError{OperationID: r.OperationID, Err: err}
	}
	info, err := sb.GetInfo(ctx)
	if err != nil {
		return Sandbox{}, &UnknownOutcomeError{OperationID: r.OperationID, Err: err}
	}
	if (r.CPUCount > 0 && info.CPUCount != r.CPUCount) || (r.MemoryMiB > 0 && info.MemoryMB != r.MemoryMiB) {
		return c.view(*info), fmt.Errorf("sandbox %s template resource mismatch: requested %d CPU/%d MiB; observed %d CPU/%d MiB; retained", info.SandboxID, r.CPUCount, r.MemoryMiB, info.CPUCount, info.MemoryMB)
	}
	result := c.view(*info)
	if err := ValidateStorageBinding(result, r.Deployment.AgentKind, r.StorageKind); err != nil {
		return result, err
	}
	c.cache(sb)
	result.TrafficToken = sb.TrafficAccessToken
	if err = c.configure(ctx, sb, r); err != nil {
		return result, fmt.Errorf("sandbox %s created; agent configuration failed: %w", sb.SandboxID, err)
	}
	return result, nil
}
func (c *Client) connect(ctx context.Context, s Scope, id string) (*sdk.Sandbox, error) {
	v, err := c.find(ctx, s, id, "")
	if err != nil {
		return nil, err
	}
	if !v.Known {
		return nil, errors.New("sandbox absent or ownership mismatch")
	}
	sb, err := c.sdk.Connect(ctx, id)
	if err == nil {
		c.cache(sb)
	}
	return sb, err
}
func (c *Client) tracked(id string) func() {
	c.mu.Lock()
	c.active[id]++
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.active[id]--
		if c.active[id] == 0 {
			delete(c.active, id)
		}
		c.mu.Unlock()
	}
}
func (c *Client) Exec(ctx context.Context, s Scope, id string, r ExecRequest) (ExecResult, error) {
	if len(r.Command) > 64*1024 {
		return ExecResult{}, errors.New("command exceeds 64 KiB limit")
	}
	done := c.tracked(id)
	defer done()
	sb, err := c.connect(ctx, s, id)
	if err != nil {
		return ExecResult{}, err
	}
	timeout := time.Duration(r.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	script := fmt.Sprintf(boundedCommand, base64.StdEncoding.EncodeToString([]byte(r.Command)), int(timeout/time.Second))
	out, err := sb.Commands().Run(ctx, "python3 -c "+shellQuote(script), sdk.CommandOptions{Timeout: timeout + 10*time.Second})
	if err != nil {
		return ExecResult{}, err
	}
	if out.ExitCode != 0 {
		return ExecResult{}, fmt.Errorf("sandbox command supervisor exited %d", out.ExitCode)
	}
	var result ExecResult
	if err = json.Unmarshal([]byte(out.Stdout), &result); err != nil {
		return ExecResult{}, fmt.Errorf("decode bounded command result: %w", err)
	}
	return result, nil
}

// HTTPTransport routes public sandbox hosts to the configured CubeProxy without
// changing DNS or host networking. The original Host header is preserved.
func (c *Client) HTTPTransport() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if c.cfg.SDK.ProxyNodeIP != "" {
		dial := &net.Dialer{Timeout: 10 * time.Second}
		t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return dial.DialContext(ctx, network, net.JoinHostPort(c.cfg.SDK.ProxyNodeIP, port))
		}
	}
	return t
}

// Captured output is drained incrementally with finite buffers. Timeout or
// excessive output kills only this command's process group.
const boundedCommand = `import base64,json,os,selectors,signal,subprocess,time
command=base64.b64decode('%s').decode()
timeout=%d
p=subprocess.Popen(['/bin/bash','-lc',command],stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True)
selector=selectors.DefaultSelector();selector.register(p.stdout,selectors.EVENT_READ,'stdout');selector.register(p.stderr,selectors.EVENT_READ,'stderr')
output={'stdout':bytearray(),'stderr':bytearray()};deadline=time.monotonic()+timeout;code=None
try:
    while selector.get_map():
        if time.monotonic()>=deadline:
            code=124;break
        for key,_ in selector.select(timeout=min(0.2,max(0,deadline-time.monotonic()))):
            data=os.read(key.fileobj.fileno(),65536)
            if not data:selector.unregister(key.fileobj);continue
            room=1048576-len(output[key.data]);output[key.data].extend(data[:room])
            if len(data)>room:code=125;break
        if code is not None:break
    if code is not None:
        try:os.killpg(p.pid,signal.SIGKILL)
        except ProcessLookupError:pass
        p.wait(timeout=5)
    else:code=p.wait(timeout=max(0.1,deadline-time.monotonic()))
finally:
    selector.close();p.stdout.close();p.stderr.close()
print(json.dumps({'ExitCode':code,'Stdout':output['stdout'].decode(errors='replace'),'Stderr':output['stderr'].decode(errors='replace')}))
`
