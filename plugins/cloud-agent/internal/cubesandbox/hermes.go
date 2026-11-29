package cubesandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"

	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

const hermesCommit = "f0d94882e89ab8d4098b5bb2f166adfb9ee0a0ab"

func hermesConfiguration(d Deployment) map[string]any {
	return map[string]any{
		"model":             map[string]any{"default": d.Model, "provider": "custom", "base_url": strings.TrimRight(d.Endpoint, "/"), "api_key": d.APIKey, "context_length": d.ContextWindow},
		"terminal":          map[string]any{"backend": "local", "cwd": "/workspace", "timeout": 60},
		"database":          map[string]any{"journal_mode": "delete"},
		"platform_toolsets": map[string]any{"api_server": []string{"terminal", "file"}},
		"gateway":           map[string]any{"api_server": map[string]any{"max_concurrent_runs": 1}},
		"compression":       map[string]any{"enabled": true, "threshold_tokens": 10000, "target_ratio": 0.15, "protect_last_n": 4},
		"auxiliary":         map[string]any{"compression": map[string]any{"provider": "custom", "model": d.Model, "base_url": strings.TrimRight(d.Endpoint, "/"), "api_key": d.APIKey, "context_length": d.ContextWindow}},
	}
}

func (c *Client) configureHermes(ctx context.Context, sb *sdk.Sandbox, r CreateRequest) error {
	if r.Deployment.Endpoint == "" || r.Deployment.Model == "" || r.Deployment.APIKey == "" || r.Deployment.ContextWindow < 16384 || r.Deployment.MaxTokens <= 0 {
		return errors.New("Hermes requires a scoped model broker and verified context/output budgets")
	}
	expected := c.cfg.HermesCompatibilityTemplates[r.TemplateID]
	if r.Deployment.ContextWindow < 64000 && !lowerDigest(expected) {
		return errors.New("Hermes small-context template is not approved")
	}
	payload, err := json.Marshal(map[string]any{
		"config": hermesConfiguration(r.Deployment), "token": c.token(r.Scope), "commit": hermesCommit,
		"bundle_sha256": expected, "context_length": r.Deployment.ContextWindow,
		"allow_gateway_reuse": r.AllowGatewayReuse, "gateway_reuse_until": r.GatewayReuseUntil,
		"identity": map[string]string{
			"owner_id": r.OwnerID, "workspace_id": r.WorkspaceID, "operation_id": r.OperationID,
			"sandbox_id": sb.SandboxID, "storage_kind": r.StorageKind, "template_id": r.TemplateID,
			"deployment_id": r.Deployment.ID, "instance_epoch": r.Deployment.InstanceEpoch,
		},
	})
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	stage := "/tmp/.cloud-hermes-" + hex.EncodeToString(nonce[:])
	if err = sb.Files().Write(ctx, stage, payload); err != nil {
		return fmt.Errorf("stage Hermes configuration: %w", err)
	}
	digest := sha256.Sum256(payload)
	script := fmt.Sprintf(hermesStart, stage, hex.EncodeToString(digest[:]))
	out, err := sb.Commands().Run(ctx, "python3 -c "+shellQuote(script), sdk.CommandOptions{Timeout: 60 * time.Second})
	if err != nil {
		return fmt.Errorf("Hermes configuration outcome unknown; preserve operation: %w", err)
	}
	if out.ExitCode != 0 {
		return errors.New("Hermes configuration rejected; inspect bounded phase status")
	}
	ready, err := hermesReadinessScript()
	if err != nil {
		return err
	}
	out, err = sb.Commands().Run(ctx, "python3 -c "+shellQuote(ready), sdk.CommandOptions{Timeout: 100 * time.Second})
	if err != nil {
		return err
	}
	if out.ExitCode != 0 {
		return errors.New("Hermes owned API did not confirm required public capabilities")
	}
	return nil
}

func hermesReadinessScript() (string, error) {
	if strings.Count(gatewayReady, "urllib.request.urlopen('http://127.0.0.1:'+str(port)+'/health',timeout=1)") != 1 {
		return "", errors.New("Hermes readiness adapter no longer matches owned process health contract")
	}
	ready := strings.Replace(gatewayReady, "/run/cloud-agent-gateway.lock", "/run/cloud-agent-hermes.lock", 1)
	ready = strings.Replace(ready, "/root/.openclaw/gateway-process.json", "/run/cloud-agent-hermes/process.json", 1)
	ready = strings.Replace(ready, "urllib.request.urlopen('http://127.0.0.1:'+str(port)+'/health',timeout=1)", hermesCapabilities, 1)

	return fmt.Sprintf(ready, 8642), nil
}

const hermesCapabilities = `config=json.loads(pathlib.Path('/run/cloud-agent-hermes/runtime.json').read_text())
            req=urllib.request.Request('http://127.0.0.1:'+str(port)+'/v1/capabilities',headers={'Authorization':'Bearer '+config['token']})
            with urllib.request.urlopen(req,timeout=2) as response:caps=json.loads(response.read(65537))
            if caps.get('object')!='hermes.api_server.capabilities' or caps.get('platform')!='hermes-agent':raise RuntimeError('unexpected Hermes capability contract')
            if not all(caps.get('features',{}).get(k) is True for k in ['run_submission','run_status','run_events_sse','session_resources']):raise RuntimeError('required Hermes API capabilities absent')
            req=urllib.request.Request('http://127.0.0.1:'+str(port)+'/api/sessions?limit=1',headers={'Authorization':'Bearer '+config['token']})
            with urllib.request.urlopen(req,timeout=2) as response:sessions=json.loads(response.read(65537))
            if not isinstance(sessions,(list,dict)):raise RuntimeError('native session collection contract absent')
            req=urllib.request.Request('http://127.0.0.1:'+str(port)+'/health/detailed',headers={'Authorization':'Bearer '+config['token']})
            with urllib.request.urlopen(req,timeout=2) as response:health=json.loads(response.read(65537))
            if health.get('status')!='ok':raise OSError('native session store is not ready')`

// Credentials and process records stay on /run. Account history, SQLite and
// workspace files remain on the workspace's bound persistent storage. Only an
// explicitly authorized resume with the same credentials and configuration may
// keep the owned process restored by the native Pause snapshot.
const hermesStart = `import fcntl,hashlib,json,os,pathlib,signal,sqlite3,stat,subprocess,sys,tempfile,time,uuid
stage=pathlib.Path('%s');expected='%s'
fd=os.open(stage,os.O_RDONLY|os.O_NOFOLLOW|os.O_CLOEXEC)
with os.fdopen(fd,'rb') as f:
    info=os.fstat(f.fileno())
    if not stat.S_ISREG(info.st_mode) or info.st_nlink!=1 or info.st_size>65536:raise RuntimeError('invalid runtime configuration stage')
    raw=f.read(65537)
if hashlib.sha256(raw).hexdigest()!=expected:raise RuntimeError('runtime configuration stage changed')
stage.unlink();request=json.loads(raw)
lock=os.open('/run/cloud-agent-hermes.lock',os.O_CREAT|os.O_RDWR|os.O_CLOEXEC|os.O_NOFOLLOW,0o600)
fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
root=pathlib.Path('/run/cloud-agent-hermes');root.mkdir(mode=0o700,exist_ok=True)
started=time.monotonic();spawned=None;spawn_ticks=None;phase_name=None
record=root/'process.json'
def ticks(pid):return pathlib.Path('/proc/'+str(pid)+'/stat').read_text().split(') ',1)[1].split()[19]
def replace(path,data):
    temporary=path.with_name('.'+path.name+'.'+uuid.uuid4().hex)
    fd=os.open(temporary,os.O_CREAT|os.O_EXCL|os.O_WRONLY|os.O_NOFOLLOW|os.O_CLOEXEC,0o600)
    with os.fdopen(fd,'wb') as f:f.write(data)
    os.replace(temporary,path)
def phase(name,error=None):
    global phase_name
    value={'phase':name,'elapsed_seconds':round(time.monotonic()-started,3),'pid':os.getpid(),'start_ticks':ticks(os.getpid())}
    if error:value.update(error_type=error,failed_phase=phase_name)
    phase_name=name
    replace(root/'phase.json',json.dumps(value).encode())
def failed(kind,error,traceback):
    if spawned is not None:
        try:
            if ticks(spawned.pid)==spawn_ticks and os.getpgid(spawned.pid)==spawned.pid:os.killpg(spawned.pid,signal.SIGTERM)
        except (FileNotFoundError,ProcessLookupError):pass
    phase('failed',kind.__name__)
    # Never put config values, environment or credential-bearing exceptions in logs.
    sys.stderr.write('Hermes configuration failed: '+kind.__name__+'\n')
sys.excepthook=failed
phase('validate_template')
descriptor=json.loads(pathlib.Path('/opt/hermes/.gpuworks-compat.json').read_text());marker=descriptor['manifest']
canonical=json.dumps(marker,sort_keys=True,separators=(',',':'),ensure_ascii=True).encode('ascii')
bundle=hashlib.sha256(canonical).hexdigest()
if bundle!=request['bundle_sha256'] or descriptor.get('bundle_sha256')!=bundle:raise RuntimeError('template compatibility bundle mismatch')
if marker.get('upstream_commit')!=request['commit'] or marker.get('version')!='0.22.6':raise RuntimeError('template pin mismatch')
if marker.get('minimum_context_length')!=16384:raise RuntimeError('unexpected small context policy')
if marker.get('opt_in_env')!={'small_context':'HERMES_ALLOW_SMALL_CONTEXT=1','foreground':'HERMES_FOREGROUND_ONLY=1'}:raise RuntimeError('template opt-in policy mismatch')
if set(marker.get('patches',{}))!={'small_context','foreground'}:raise RuntimeError('template policy patch missing')
for name,digest in marker.get('files',{}).items():
    relative=pathlib.PurePosixPath(name)
    if relative.is_absolute() or '..' in relative.parts:raise RuntimeError('invalid compatibility source path')
    source=pathlib.Path('/opt/hermes/source')/name
    fd=os.open(source,os.O_RDONLY|os.O_NOFOLLOW|os.O_CLOEXEC)
    with os.fdopen(fd,'rb') as f:actual=hashlib.file_digest(f,'sha256').hexdigest()
    if actual!=digest:raise RuntimeError('patched Hermes source digest mismatch')
if not marker.get('files'):raise RuntimeError('compatibility source proofs missing')
phase('verify_state_storage')
home=pathlib.Path('/root/.hermes');home.mkdir(mode=0o700,exist_ok=True)
# A successful file write does not prove SQLite or Hermes profile locks work.
# Probe only a new private directory; never repair or truncate native state.
with tempfile.TemporaryDirectory(prefix='.gpuworks-storage-check-',dir=home) as scratch:
    probe=pathlib.Path(scratch)
    with (probe/'truncate').open('w+b') as f:
        f.write(b'persist');f.flush();f.seek(0);f.truncate();os.fsync(f.fileno())
    database=probe/'state.db'
    connection=sqlite3.connect(database,timeout=2)
    try:
        connection.execute('PRAGMA journal_mode=DELETE')
        connection.execute('CREATE TABLE probe(value INTEGER)')
        connection.execute('INSERT INTO probe VALUES(1)');connection.commit()
        connection.execute('INSERT INTO probe VALUES(2)');connection.rollback()
    finally:connection.close()
    connection=sqlite3.connect(database,timeout=2)
    try:
        if connection.execute('SELECT value FROM probe').fetchall()!=[(1,)]:raise RuntimeError('persistent SQLite transaction verification failed')
    finally:connection.close()
phase('check_gateway_reuse')
# The opt-in is a lifecycle decision, not part of the effective configuration.
# An old record without this versioned proof always follows the cold path.
runtime_contract='gpuworks-hermes-runtime/v2'
effective={key:value for key,value in request.items() if key not in ('allow_gateway_reuse','gateway_reuse_until')}
configuration_sha256=hashlib.sha256(json.dumps(effective,sort_keys=True,separators=(',',':')).encode()).hexdigest()
if request.get('allow_gateway_reuse') is True and type(request.get('gateway_reuse_until')) is int and time.time()<request['gateway_reuse_until'] and record.exists():
    saved=json.loads(record.read_text());pid=saved['pid']
    try:
        raw=pathlib.Path('/proc/'+str(pid)+'/stat').read_text().split(') ',1)[1].split()
        owned=raw[19]==saved['start_ticks'] and os.getpgid(pid)==pid and raw[0]!='Z'
        compatible=saved.get('runtime_contract')==runtime_contract and saved.get('configuration_sha256')==configuration_sha256
        config=home/'config.yaml';public=pathlib.Path('/workspace')
        paths=config.is_symlink() and os.readlink(config)==str(root/'config.yaml') and public.is_symlink() and os.readlink(public)==str(home/'workspace')
        unchanged=json.loads((root/'config.yaml').read_text())==request['config'] and json.loads((root/'runtime.json').read_text()).get('token')==request['token']
        if owned and compatible and paths and unchanged:
            # The caller still performs the full owned-listener, authenticated
            # capabilities and session-store readiness checks before dispatch.
            phase('reused');sys.exit(0)
    except (FileNotFoundError,ProcessLookupError):pass
phase('stop_previous')
if record.exists():
    saved=json.loads(record.read_text());pid=saved['pid']
    try:
        if ticks(pid)!=saved['start_ticks'] or os.getpgid(pid)!=pid:raise RuntimeError('owned Hermes PID identity changed')
        os.killpg(pid,signal.SIGTERM)
        for i in range(100):
            if not pathlib.Path('/proc/'+str(pid)).exists():break
            time.sleep(0.05)
        else:os.killpg(pid,signal.SIGKILL)
    except (FileNotFoundError,ProcessLookupError):pass
phase('configure')
workspace=home/'workspace';workspace.mkdir(mode=0o700,exist_ok=True)
public=pathlib.Path('/workspace')
if public.is_symlink():
    if os.readlink(public)!=str(workspace):raise RuntimeError('unexpected workspace symlink')
elif public.exists():
    if not public.is_dir() or any(public.iterdir()):raise RuntimeError('unexpected nonempty workspace outside persistent mount')
    public.rmdir();public.symlink_to(workspace,target_is_directory=True)
else:public.symlink_to(workspace,target_is_directory=True)
replace(root/'config.yaml',json.dumps(request['config']).encode())
config=home/'config.yaml'
if config.is_symlink():
    if os.readlink(config)!=str(root/'config.yaml'):raise RuntimeError('unexpected persistent Hermes configuration symlink')
elif config.exists():raise RuntimeError('unexpected persistent Hermes configuration; preserve for migration')
else:config.symlink_to(root/'config.yaml')
replace(root/'runtime.json',json.dumps({'token':request['token']}).encode())
env=dict(os.environ,HERMES_HOME=str(home),HERMES_SKIP_UPDATE_CHECK='1',API_SERVER_ENABLED='true',API_SERVER_HOST='0.0.0.0',API_SERVER_PORT='8642',API_SERVER_KEY=request['token'],HERMES_FOREGROUND_ONLY='1')
if request['context_length']<64000:env['HERMES_ALLOW_SMALL_CONTEXT']='1'
else:env.pop('HERMES_ALLOW_SMALL_CONTEXT',None)
phase('launch')
with (root/'gateway.log').open('ab') as log:
    p=subprocess.Popen(['/opt/hermes/venv/bin/python','-m','hermes_cli.main','gateway','run','--external-supervisor','--no-supervise'],cwd='/opt/hermes/source',env=env,stdin=subprocess.DEVNULL,stdout=log,stderr=log,start_new_session=True)
    spawned=p;spawn_ticks=ticks(p.pid)
    replace(record,json.dumps({'pid':p.pid,'start_ticks':spawn_ticks,'runtime_contract':runtime_contract,'configuration_sha256':configuration_sha256}).encode())
    time.sleep(0.2)
    if p.poll() is not None:raise RuntimeError('new Hermes gateway exited')
phase('started')
`

// Native status is an additional veto. It does not substitute for foreground
// policy: upstream process_completions counts queued notifications, not all
// running background commands.
const hermesIdle = `import json,pathlib,urllib.request
config=json.loads(pathlib.Path('/run/cloud-agent-hermes/runtime.json').read_text())
request=urllib.request.Request('http://127.0.0.1:8642/health/detailed',headers={'Authorization':'Bearer '+config['token']})
with urllib.request.urlopen(request,timeout=3) as response:health=json.loads(response.read(65537))
queues=health.get('readiness',{}).get('checks',{}).get('background_queues',{})
if health.get('status')!='ok' or health.get('platform')!='hermes-agent':raise RuntimeError('native gateway health is not verified')
for name in ['active_api_runs','process_completions','active_delegations']:
    if type(queues.get(name)) is not int or queues[name]!=0:raise RuntimeError('native gateway has active or unverified work')
if type(health.get('active_agents')) is not int or health['active_agents']!=0:raise RuntimeError('native agent work remains')
`
