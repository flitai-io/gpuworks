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

// Execute the production fragment, including the next phase boundary. Replacing
// only its fixed home path keeps the test away from real gateway/native state.
func TestHermesStateStorageProbePreservesStateAndGatesStop(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	generated := fmt.Sprintf(hermesStart, "/tmp/unused-config", strings.Repeat("a", 64))
	begin := strings.Index(generated, "phase('verify_state_storage')")
	end := strings.Index(generated, "phase('check_gateway_reuse')")
	if begin < 0 || end <= begin {
		t.Fatal("production storage-check phase boundaries missing")
	}
	fragment := generated[begin : end+len("phase('check_gateway_reuse')")]
	if strings.Count(fragment, "pathlib.Path('/root/.hermes')") != 1 {
		t.Fatal("production storage home changed; inspect extraction before running")
	}
	fragment = strings.Replace(fragment, "pathlib.Path('/root/.hermes')", "pathlib.Path(home_path)", 1)
	for _, fault := range []string{"none", "truncate", "sqlite_commit"} {
		t.Run(fault, func(t *testing.T) {
			input, err := json.Marshal(map[string]string{"fragment": fragment, "fault": fault})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, python, "-c", hermesStorageProbeHarness)
			command.Stdin = strings.NewReader(string(input))
			if out, err := command.CombinedOutput(); err != nil {
				t.Fatalf("production storage probe %s: %v; %s", fault, err, out)
			}
		})
	}
}

// The filesystem and SQLite calls are real. Faults affect only the new private
// probe: native-state bytes/metadata are snapshotted before instrumentation.
const hermesStorageProbeHarness = `import errno,hashlib,json,os,pathlib,sqlite3,sys,tempfile
request=json.load(sys.stdin)
with tempfile.TemporaryDirectory(prefix='hermes-storage-regression-') as directory:
    home_path=str(pathlib.Path(directory)/'home')
    home=pathlib.Path(home_path);home.mkdir(mode=0o700)
    (home/'sentinel').write_bytes(b'native sentinel\x00unchanged')
    native=sqlite3.connect(home/'state.db')
    native.execute('CREATE TABLE native_state(value TEXT)')
    native.execute("INSERT INTO native_state VALUES('keep')");native.commit();native.close()
    def snapshot():
        result={}
        for path in home.rglob('*'):
            if path.is_file():
                stat=path.stat()
                result[str(path.relative_to(home))]=(hashlib.sha256(path.read_bytes()).hexdigest(),stat.st_ino,stat.st_size,stat.st_mtime_ns,stat.st_mode)
        return result
    before=snapshot();phases=[];calls=[]
    def phase(name):phases.append(name)
    original_open=pathlib.Path.open
    class FailingTruncate:
        def __init__(self,wrapped):self.wrapped=wrapped
        def __getattr__(self,name):return getattr(self.wrapped,name)
        def __enter__(self):self.wrapped.__enter__();return self
        def __exit__(self,*args):return self.wrapped.__exit__(*args)
        def truncate(self,*args):
            calls.append('truncate_fault')
            raise OSError(errno.ENOENT,'injected private probe truncate failure')
    def instrumented_open(path,*args,**kwargs):
        wrapped=original_open(path,*args,**kwargs)
        if request['fault']=='truncate' and path.name=='truncate' and path.parent.name.startswith('.gpuworks-storage-check-'):
            return FailingTruncate(wrapped)
        return wrapped
    original_connect=sqlite3.connect
    class ObservedConnection(sqlite3.Connection):
        def execute(self,sql,*args,**kwargs):
            calls.append(sql)
            return super().execute(sql,*args,**kwargs)
        def commit(self):
            calls.append('commit')
            if request['fault']=='sqlite_commit':
                raise sqlite3.OperationalError('injected private probe disk I/O error')
            return super().commit()
        def rollback(self):
            calls.append('rollback')
            return super().rollback()
    def instrumented_connect(database,*args,**kwargs):
        assert pathlib.Path(database).parent.name.startswith('.gpuworks-storage-check-')
        calls.append('connect')
        return original_connect(database,*args,factory=ObservedConnection,**kwargs)
    pathlib.Path.open=instrumented_open;sqlite3.connect=instrumented_connect
    failure=None
    try:
        exec(compile(request['fragment'],'production-hermes-storage-probe','exec'),globals())
    except Exception as error:failure=error
    finally:pathlib.Path.open=original_open;sqlite3.connect=original_connect
    assert snapshot()==before,'existing native files changed'
    assert sorted(path.name for path in home.iterdir())==['sentinel','state.db'],'private probe directory leaked'
    assert phases[0]=='verify_state_storage'
    if request['fault']=='none':
        assert failure is None,repr(failure)
        assert phases==['verify_state_storage','check_gateway_reuse'],phases
        assert calls.count('connect')==2 and calls.count('commit')==1 and calls.count('rollback')==1,calls
        assert 'PRAGMA journal_mode=DELETE' in calls and 'SELECT value FROM probe' in calls,calls
    else:
        assert failure is not None,'storage failure swallowed'
        assert phases==['verify_state_storage'],'stop_previous ran after failed storage verification'
        if request['fault']=='truncate':
            assert isinstance(failure,OSError) and failure.errno==errno.ENOENT,repr(failure)
            assert calls==['truncate_fault'],calls
        else:
            assert isinstance(failure,sqlite3.OperationalError) and 'disk I/O error' in str(failure),repr(failure)
            assert calls.count('connect')==1 and calls.count('commit')==1 and 'rollback' not in calls,calls
    print('production_fragment_ok fault='+request['fault'])
`
