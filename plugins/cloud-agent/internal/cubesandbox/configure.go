package cubesandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

type openClawConfig struct {
	Gateway gatewayConfig `json:"gateway"`
	Models  modelsConfig  `json:"models"`
	Agents  agentsConfig  `json:"agents"`
	Tools   toolsConfig   `json:"tools"`
}
type toolsConfig struct {
	Profile string   `json:"profile"`
	Allow   []string `json:"allow"`
	Deny    []string `json:"deny"`
}
type gatewayConfig struct {
	Mode string     `json:"mode"`
	Port int        `json:"port"`
	Bind string     `json:"bind"`
	Auth authConfig `json:"auth"`
	HTTP httpConfig `json:"http"`
}
type authConfig struct {
	Mode  string `json:"mode"`
	Token string `json:"token"`
}
type httpConfig struct {
	Endpoints endpointsConfig `json:"endpoints"`
}
type endpointsConfig struct {
	Responses enabledConfig `json:"responses"`
}
type enabledConfig struct {
	Enabled bool `json:"enabled"`
}
type modelsConfig struct {
	Mode      string                   `json:"mode"`
	Providers map[string]modelProvider `json:"providers"`
}
type modelProvider struct {
	BaseURL string        `json:"baseUrl"`
	APIKey  string        `json:"apiKey"`
	API     string        `json:"api"`
	Models  []modelConfig `json:"models"`
}
type modelConfig struct {
	ID            string      `json:"id"`
	Name          string      `json:"name"`
	Reasoning     bool        `json:"reasoning"`
	Input         []string    `json:"input"`
	ContextWindow int         `json:"contextWindow"`
	MaxTokens     int         `json:"maxTokens"`
	Compat        modelCompat `json:"compat"`
}
type modelCompat struct {
	SupportsUsageInStreaming bool `json:"supportsUsageInStreaming"`
}

func workspaceModelConfig(deployment Deployment) modelConfig {
	return modelConfig{
		ID: deployment.Model, Name: deployment.Model, Input: []string{"text"},
		ContextWindow: deployment.ContextWindow, MaxTokens: deployment.MaxTokens,
		// Our broker/backend supports standard usage chunks. OpenClaw otherwise
		// disables usage by default when normalizing custom provider URLs.
		Compat: modelCompat{SupportsUsageInStreaming: true},
	}
}

type agentsConfig struct {
	Defaults agentDefaults `json:"defaults"`
}
type agentDefaults struct {
	Workspace     string            `json:"workspace"`
	Model         primaryModel      `json:"model"`
	ContextTokens int               `json:"contextTokens"`
	Compaction    *compactionConfig `json:"compaction,omitempty"`
}
type compactionConfig struct {
	ReserveTokens      int `json:"reserveTokens"`
	ReserveTokensFloor int `json:"reserveTokensFloor"`
	KeepRecentTokens   int `json:"keepRecentTokens"`
}
type primaryModel struct {
	Primary string `json:"primary"`
}

func workspaceAgentDefaults(deployment Deployment) agentDefaults {
	// OpenClaw estimates prompt tokens before provider tokenization. Keep a
	// margin for tool/schema framing; retain the actual model window above.
	defaults := agentDefaults{
		Workspace:     "/workspace",
		Model:         primaryModel{Primary: "gpuworks/" + deployment.Model},
		ContextTokens: max(1, deployment.ContextWindow-512),
	}
	if deployment.ContextWindow <= 16384 {
		// Pi defaults reserve 16384 and retain 20000 recent tokens. Those
		// defaults cannot fit this deployment; explicitly budget both values.
		reserve := min(max(1, deployment.MaxTokens+512), max(1, defaults.ContextTokens/2))
		defaults.Compaction = &compactionConfig{
			ReserveTokens: reserve, ReserveTokensFloor: reserve,
			KeepRecentTokens: min(2048, max(1, defaults.ContextTokens/4)),
		}
	}
	return defaults
}

func (c *Client) configure(ctx context.Context, sb *sdk.Sandbox, r CreateRequest) error {
	if r.Deployment.AgentKind == "hermes" {
		return c.configureHermes(ctx, sb, r)
	}
	if r.Deployment.Endpoint == "" || r.Deployment.Model == "" || r.Deployment.APIKey == "" {
		return errors.New("workspace-scoped model broker endpoint, model and token required")
	}
	if r.Deployment.ContextWindow <= 0 || r.Deployment.MaxTokens <= 0 {
		return errors.New("deployment context window and max tokens are required")
	}
	cfg := openClawConfig{
		Tools:   foregroundTools(),
		Gateway: gatewayConfig{Mode: "local", Port: c.cfg.GatewayPort, Bind: "lan", Auth: authConfig{Mode: "token", Token: c.token(r.Scope)}, HTTP: httpConfig{Endpoints: endpointsConfig{Responses: enabledConfig{Enabled: true}}}},
		Models:  modelsConfig{Mode: "replace", Providers: map[string]modelProvider{"gpuworks": {BaseURL: strings.TrimRight(r.Deployment.Endpoint, "/"), APIKey: r.Deployment.APIKey, API: "openai-completions", Models: []modelConfig{workspaceModelConfig(r.Deployment)}}}},
		Agents:  agentsConfig{Defaults: workspaceAgentDefaults(r.Deployment)},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	prepare, err := sb.Commands().Run(ctx, "mkdir -p /root/.openclaw/workspace && if [ -d /workspace ] && [ ! -L /workspace ]; then cp -an /workspace/. /root/.openclaw/workspace/ && rm -rf /workspace; fi && ln -sfn /root/.openclaw/workspace /workspace && chmod 700 /root/.openclaw", sdk.CommandOptions{Timeout: 10 * time.Second})
	if err != nil {
		return err
	}
	if prepare.ExitCode != 0 {
		return fmt.Errorf("prepare OpenClaw state: exit %d", prepare.ExitCode)
	}
	out, err := sb.Commands().Run(ctx, "python3 -c "+shellQuote(fmt.Sprintf(restartGateway, base64.StdEncoding.EncodeToString(data))), sdk.CommandOptions{Timeout: 60 * time.Second})
	if err != nil {
		return fmt.Errorf("configure gateway (outcome unknown; inspect /run/cloud-agent-gateway-state.json before retry): %w", err)
	}
	if out.ExitCode != 0 {
		return fmt.Errorf("start OpenClaw Gateway: exit %d (template must provide official openclaw executable)", out.ExitCode)
	}
	// A successful shell background launch is not readiness. Poll the official
	// Gateway health route inside this sandbox with an external context deadline.
	ready, err := sb.Commands().Run(ctx, "python3 -c "+shellQuote(fmt.Sprintf(gatewayReady, c.cfg.GatewayPort)), sdk.CommandOptions{Timeout: 100 * time.Second})
	if err != nil {
		return err
	}
	if ready.ExitCode != 0 {
		return errors.New("OpenClaw Gateway failed readiness; preserve sandbox gateway.log")
	}
	return nil
}
func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

// PID and kernel start ticks survive a snapshot. Together they identify only
// this plugin-launched gateway, avoiding broad process-name matching or killing
// a process that reused an old PID. A new process group owns its descendants.
const restartGateway = `import base64,fcntl,json,os,pathlib,signal,subprocess,sys,time,uuid
root=pathlib.Path('/root/.openclaw');record=root/'gateway-process.json'
# Each sandbox belongs to one workspace. Keep the lock off its remote volume;
# process exit releases it even if a cancelled SDK request leaves Python alive.
lock=os.open('/run/cloud-agent-gateway.lock',os.O_CREAT|os.O_RDWR|os.O_CLOEXEC|os.O_NOFOLLOW,0o600)
try:fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
except BlockingIOError:raise RuntimeError('gateway configuration already running; preserve in-flight operation')
started=time.monotonic();stage='begin';spawned=None;spawn_ticks=None
def ticks(pid):
    return pathlib.Path('/proc/'+str(pid)+'/stat').read_text().split(') ',1)[1].split()[19]
def phase(name,error=None):
    global stage
    stage=name;value={'phase':name,'elapsed_seconds':round(time.monotonic()-started,3),'pid':os.getpid(),'start_ticks':ticks(os.getpid())}
    if error:value['error_type']=error
    target='/run/cloud-agent-gateway-state.json';temporary=target+'.'+uuid.uuid4().hex
    fd=os.open(temporary,os.O_CREAT|os.O_EXCL|os.O_WRONLY|os.O_CLOEXEC|os.O_NOFOLLOW,0o600)
    with os.fdopen(fd,'w') as f:json.dump(value,f)
    os.replace(temporary,target)
def failed(kind,error,traceback):
    if spawned is not None:
        try:
            if ticks(spawned.pid)==spawn_ticks and os.getpgid(spawned.pid)==spawned.pid:os.killpg(spawned.pid,signal.SIGTERM)
        except (FileNotFoundError,ProcessLookupError):pass
    phase(stage+'_failed',kind.__name__)
    sys.__excepthook__(kind,error,traceback)
sys.excepthook=failed
phase('stop_previous')
if record.exists():
    saved=json.loads(record.read_text());pid=saved['pid']
    try:
        if ticks(pid)!=saved['start_ticks'] or os.getpgid(pid)!=pid:
            raise RuntimeError('gateway PID identity changed; preserve unknown process')
        os.killpg(pid,signal.SIGTERM)
        for i in range(100):
            if not pathlib.Path('/proc/'+str(pid)).exists():break
            time.sleep(0.05)
        else:os.killpg(pid,signal.SIGKILL)
    except ProcessLookupError:pass
    except FileNotFoundError:pass
# Replace a fresh inode only after the old watcher has stopped. Direct SDK
# overwrite on a mounted remote volume may retain stale length/cache contents.
payload=base64.b64decode('%s');json.loads(payload)
flags=os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW|os.O_CLOEXEC
def durable_replace(name,data):
    parent=os.open(root,flags);temporary='.cloud-config-'+uuid.uuid4().hex
    try:
        fd=os.open(temporary,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW|os.O_CLOEXEC,0o600,dir_fd=parent)
        with os.fdopen(fd,'wb') as f:f.write(data);f.flush();os.fsync(f.fileno())
        phase(name+'_rename')
        os.rename(temporary,name,src_dir_fd=parent,dst_dir_fd=parent)
        phase(name+'_directory_sync')
        os.fsync(parent)
    finally:
        try:os.unlink(temporary,dir_fd=parent)
        except FileNotFoundError:pass
        os.close(parent)
phase('write_config')
durable_replace('openclaw.json',payload)
phase('launch_gateway')
with (root/'gateway.log').open('ab') as log:
    p=subprocess.Popen(['/usr/local/bin/openclaw','gateway'],stdin=subprocess.DEVNULL,stdout=log,stderr=log,start_new_session=True)
    spawned=p;spawn_ticks=ticks(p.pid)
    phase('record_gateway')
    durable_replace('gateway-process.json',json.dumps({'pid':p.pid,'start_ticks':spawn_ticks}).encode())
    time.sleep(0.2)
    if p.poll() is not None:raise RuntimeError('new gateway exited before readiness')
phase('started')
`

const gatewayReady = `import fcntl,json,os,pathlib,time,urllib.request
port=%d
lock=os.open('/run/cloud-agent-gateway.lock',os.O_CREAT|os.O_RDWR|os.O_CLOEXEC|os.O_NOFOLLOW,0o600)
try:fcntl.flock(lock,fcntl.LOCK_SH|fcntl.LOCK_NB)
except BlockingIOError:raise RuntimeError('gateway configuration still running; preserve in-flight operation')
saved=json.loads(pathlib.Path('/root/.openclaw/gateway-process.json').read_text());leader=saved['pid']
for attempt in range(180):
    try:
        raw=pathlib.Path('/proc/'+str(leader)+'/stat').read_text().split(') ',1)[1].split()
        if raw[19]!=saved['start_ticks'] or raw[0]=='Z':raise RuntimeError('new gateway process exited')
        sockets=set()
        for table in ['/proc/net/tcp','/proc/net/tcp6']:
            for line in pathlib.Path(table).read_text().splitlines()[1:]:
                row=line.split()
                if row[3]=='0A' and int(row[1].rsplit(':',1)[1],16)==port:sockets.add('socket:['+row[9]+']')
        owned=False
        for process in pathlib.Path('/proc').iterdir():
            if not process.name.isdigit():continue
            try:
                if os.getpgid(int(process.name))!=leader:continue
                if any(os.readlink(fd) in sockets for fd in (process/'fd').iterdir()):owned=True;break
            except (FileNotFoundError,ProcessLookupError,PermissionError):continue
        if owned:
            urllib.request.urlopen('http://127.0.0.1:'+str(port)+'/health',timeout=1)
            break
    except (OSError,urllib.error.URLError):pass
    time.sleep(0.5)
else:raise RuntimeError('new owned gateway did not become ready')
`

// OpenClaw 2026.5.7 derives exec.allowBackground from whether the process tool
// passes its tool policy (src/agents/pi-tools.ts). Denying process disables both
// explicit background=true and automatic yield; exec waits for run.promise.
// Session delegation tools are denied because their runs can outlive the main
// Responses stream. This does not prohibit shell-level nohup/ampersand jobs.
func foregroundTools() toolsConfig {
	return toolsConfig{Profile: "coding", Allow: []string{"read", "write", "edit", "exec"}, Deny: []string{"process", "sessions_spawn", "sessions_yield", "subagents", "sessions_send"}}
}
