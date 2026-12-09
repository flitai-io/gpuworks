package cubesandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// This tests only the production reuse guard with an owned real process. A
// reused decision must still pass the separate authenticated readiness checks.
func TestHermesGatewayReuseRequiresCompleteUnexpiredOwnedProof(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	generated := fmt.Sprintf(hermesStart, "/tmp/unused", strings.Repeat("a", 64))
	begin := strings.Index(generated, "phase('check_gateway_reuse')")
	end := strings.Index(generated, "phase('stop_previous')")
	if begin < 0 || end <= begin {
		t.Fatal("production reuse phase boundaries missing")
	}
	fragment := generated[begin : end+len("phase('stop_previous')")]
	if strings.Count(fragment, "pathlib.Path('/workspace')") != 1 {
		t.Fatal("production public workspace path changed")
	}
	fragment = strings.Replace(fragment, "pathlib.Path('/workspace')", "public_path", 1)
	for _, scenario := range []string{"valid", "renewed_authorization", "not_allowed", "expired", "token", "broker_key", "config_file", "runtime_token", "epoch", "identity", "missing_fingerprint", "contract", "pid_ticks", "zombie", "config_path", "workspace_path"} {
		t.Run(scenario, func(t *testing.T) {
			input, err := json.Marshal(map[string]string{"fragment": fragment, "scenario": scenario})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, python, "-c", hermesReuseGuardHarness)
			command.Stdin = strings.NewReader(string(input))
			if out, err := command.CombinedOutput(); err != nil {
				t.Fatalf("reuse guard %s: %v; %s", scenario, err, out)
			}
		})
	}
}

const hermesReuseGuardHarness = `import hashlib,json,os,pathlib,signal,subprocess,sys,tempfile,time
fixture=json.load(sys.stdin);scenario=fixture['scenario']
with tempfile.TemporaryDirectory(prefix='hermes-owned-reuse-') as temporary:
    root=pathlib.Path(temporary)/'runtime';root.mkdir()
    home=pathlib.Path(temporary)/'home';home.mkdir();(home/'workspace').mkdir()
    public_path=pathlib.Path(temporary)/'workspace';public_path.symlink_to(home/'workspace')
    (home/'config.yaml').symlink_to(root/'config.yaml')
    record=root/'pid.json'
    request={'token':'gateway-token','config':{'model':{'api_key':'broker-key'}},'identity':{'owner_id':'owner','workspace_id':'workspace','sandbox_id':'sandbox','storage_kind':'cube-rootfs-pause-v1','template_id':'template','operation_id':'operation','deployment_id':'deployment','instance_epoch':'epoch'},'context_length':16384,'allow_gateway_reuse':True,'gateway_reuse_until':int(time.time())+120}
    (root/'config.yaml').write_text(json.dumps(request['config']))
    (root/'runtime.json').write_text(json.dumps({'token':request['token']}))
    effective={key:value for key,value in request.items() if key not in ('allow_gateway_reuse','gateway_reuse_until')}
    digest=hashlib.sha256(json.dumps(effective,sort_keys=True,separators=(',',':')).encode()).hexdigest()
    # Only this process group is ever cleaned up. The zombie case deliberately
    # leaves our exited child unreaped until the production /proc check runs.
    process=subprocess.Popen(['sleep','30'] if scenario!='zombie' else ['sh','-c','exit 0'],start_new_session=True)
    try:
        def stat():return pathlib.Path('/proc/'+str(process.pid)+'/stat').read_text().split(') ',1)[1].split()
        if scenario=='zombie':
            deadline=time.monotonic()+1
            while stat()[0]!='Z' and time.monotonic()<deadline:time.sleep(.005)
            assert stat()[0]=='Z'
        saved={'pid':process.pid,'start_ticks':stat()[19],'runtime_contract':'gpuworks-hermes-runtime/v2','configuration_sha256':digest}
        if scenario=='renewed_authorization':request['gateway_reuse_until']+=60
        elif scenario=='not_allowed':request['allow_gateway_reuse']=False
        elif scenario=='expired':request['gateway_reuse_until']=int(time.time())-1
        elif scenario=='token':request['token']='new-gateway-token'
        elif scenario=='broker_key':request['config']['model']['api_key']='new-broker-key'
        elif scenario=='config_file':(root/'config.yaml').write_text('{}')
        elif scenario=='runtime_token':(root/'runtime.json').write_text('{"token":"other"}')
        elif scenario=='epoch':request['identity']['instance_epoch']='other-epoch'
        elif scenario=='identity':request['identity']['workspace_id']='other-workspace'
        elif scenario=='missing_fingerprint':saved.pop('configuration_sha256')
        elif scenario=='contract':saved['runtime_contract']='old-contract'
        elif scenario=='pid_ticks':saved['start_ticks']='0'
        elif scenario=='config_path':(home/'config.yaml').unlink();(home/'config.yaml').symlink_to(root/'other-config')
        elif scenario=='workspace_path':public_path.unlink();public_path.symlink_to(home/'other-workspace')
        record.write_text(json.dumps(saved));phases=[]
        def phase(name):phases.append(name)
        exited=False
        try:exec(compile(fixture['fragment'],'production-hermes-reuse-guard','exec'),globals())
        except SystemExit as result:
            assert result.code==0,result.code
            exited=True
        expected=scenario in ('valid','renewed_authorization')
        assert exited==expected,(scenario,phases)
        assert phases==(['check_gateway_reuse','reused'] if expected else ['check_gateway_reuse','stop_previous']),(scenario,phases)
        # No stop_previous body was extracted: this guard test never sends a
        # signal, starts a gateway or substitutes a fake readiness response.
        assert stat()[19]==saved['start_ticks'] or scenario=='pid_ticks'
    finally:
        try:os.killpg(process.pid,signal.SIGKILL)
        except ProcessLookupError:pass
        process.wait(timeout=2)
    print('production_reuse_guard_ok scenario='+scenario)
`
