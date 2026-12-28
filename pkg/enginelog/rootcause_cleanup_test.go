package enginelog_test

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/pkg/enginelog"
)

// GWKS-1284: when vLLM's EngineCore aborts startup (here with a multi-node KV
// cache spec assertion), multiprocessing's exit cleanup (util._exit_function ->
// os.kill) can raise a secondary PermissionError. That cleanup exception must
// not overwrite the real startup failure, while genuine standalone
// PermissionErrors must still be reported normally.
func TestRootCauseIgnoresExitCleanupPermissionError(t *testing.T) {
	const (
		wantKVConflict = "AssertionError: The KV cache specs for the same layer are different across workers. This is not supported yet."
		lineA          = "(EngineCore pid=542) " + wantKVConflict + "\n"
		linesB         = "(EngineCore pid=542)     util._exit_function()\n" +
			"(EngineCore pid=542)     os.kill(self.pid, sig)\n" +
			"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied\n"
		lineC = "(APIServer pid=1) RuntimeError: Engine core initialization failed. See root cause above. Failed core proc(s): {}\n"
	)

	fullChainedTraceback := strings.Join([]string{
		"(EngineCore pid=542) Process EngineCore:",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/process.py", line 314, in _bootstrap`,
		"(EngineCore pid=542)     self.run()",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/v1/core/kv_cache_utils.py", line 812, in unify_kv_cache_configs`,
		"(EngineCore pid=542)     assert spec == ref_spec, (",
		"(EngineCore pid=542) " + wantKVConflict,
		"(EngineCore pid=542) ",
		"(EngineCore pid=542) During handling of the above exception, another exception occurred:",
		"(EngineCore pid=542) ",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/process.py", line 317, in _bootstrap`,
		"(EngineCore pid=542)     util._exit_function()",
		"(EngineCore pid=542)     ^^^^^^^^^^^^^^^^^^^^^",
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/util.py", line 360, in _exit_function`,
		"(EngineCore pid=542)     p._popen.terminate()",
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/popen_fork.py", line 63, in terminate`,
		"(EngineCore pid=542)     self._send_signal(signal.SIGTERM)",
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/popen_fork.py", line 58, in _send_signal`,
		"(EngineCore pid=542)     os.kill(self.pid, sig)",
		"(EngineCore pid=542)     ^^^^^^^^^^^^^^^^^^^^^^",
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied",
		strings.TrimSuffix(lineC, "\n"),
	}, "\n") + "\n"

	interleavedWorker := lineA +
		"(EngineCore pid=542)     util._exit_function()\n" +
		"(Worker_TP0 pid=600) INFO 12-25 14:00:01 [worker.py:55] Worker shutting down\n" +
		"(EngineCore pid=542)     os.kill(self.pid, sig)\n" +
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied\n" +
		lineC

	atexitOld := lineA +
		"(EngineCore pid=542) Error in atexit._run_exitfuncs:\n" +
		"(EngineCore pid=542) Traceback (most recent call last):\n" +
		`(EngineCore pid=542)   File "/usr/local/lib/python3.11/site-packages/vllm/cleanup.py", line 19, in _cleanup` + "\n" +
		"(EngineCore pid=542)     os.unlink(lock_path)\n" +
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied\n" +
		lineC

	atexitPy312 := lineA +
		"(EngineCore pid=542) Exception ignored in atexit callback <function _exit_function at 0x7f1234567890>:\n" +
		"(EngineCore pid=542) Traceback (most recent call last):\n" +
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/popen_fork.py", line 58, in _send_signal` + "\n" +
		"(EngineCore pid=542)     os.kill(self.pid, sig)\n" +
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied\n" +
		lineC

	destructorIgnored := lineA +
		"(EngineCore pid=542) Exception ignored in: <function SharedMemory.__del__ at 0x7f1234567890>\n" +
		"(EngineCore pid=542) Traceback (most recent call last):\n" +
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/shared_memory.py", line 188, in __del__` + "\n" +
		"(EngineCore pid=542)     self.close()\n" +
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied\n" +
		lineC

	finalizingPy313 := lineA +
		"(EngineCore pid=542) Exception ignored while finalizing file <_io.FileIO name=7>:\n" +
		"(EngineCore pid=542) Traceback (most recent call last):\n" +
		`(EngineCore pid=542)   File "/usr/lib/python3.13/io.py", line 12, in close` + "\n" +
		"(EngineCore pid=542)     os.close(self.fd)\n" +
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied\n" +
		lineC

	chainedInsideCleanup := strings.Join([]string{
		strings.TrimSuffix(lineA, "\n"),
		"(EngineCore pid=542) Error in atexit._run_exitfuncs:",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/site-packages/vllm/cleanup.py", line 19, in _cleanup`,
		"(EngineCore pid=542)     os.unlink(lock_path)",
		"(EngineCore pid=542) OSError: [Errno 16] Device or resource busy",
		"(EngineCore pid=542) ",
		"(EngineCore pid=542) During handling of the above exception, another exception occurred:",
		"(EngineCore pid=542) ",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/site-packages/vllm/cleanup.py", line 25, in _cleanup`,
		"(EngineCore pid=542)     os.kill(worker_pid, sig)",
		"(EngineCore pid=542) PermissionError: [Errno 13] Permission denied",
		strings.TrimSuffix(lineC, "\n"),
	}, "\n") + "\n"

	directCauseInsideCleanup := strings.Replace(
		chainedInsideCleanup,
		"During handling of the above exception, another exception occurred:",
		"The above exception was the direct cause of the following exception:",
		1,
	)

	loggerPrefixedCleanup := lineA +
		"(EngineCore pid=542) ERROR 12-25 14:00:01 [core.py:1183]     util._exit_function()\n" +
		"(EngineCore pid=542) ERROR 12-25 14:00:01 [core.py:1183]     os.kill(self.pid, sig)\n" +
		"(EngineCore pid=542) ERROR 12-25 14:00:01 [core.py:1183] PermissionError: [Errno 13] Permission denied\n" +
		lineC

	appLoggerPrefixedCleanup := lineA +
		"(EngineCore pid=542) [ERROR] 2026-12-25-14:00:01 (PID:542)     util._exit_function()\n" +
		"(EngineCore pid=542) [ERROR] 2026-12-25-14:00:01 (PID:542)     os.kill(self.pid, sig)\n" +
		"(EngineCore pid=542) [ERROR] 2026-12-25-14:00:01 (PID:542) PermissionError: [Errno 13] Permission denied\n" +
		lineC

	for _, tc := range []struct {
		name string
		log  string
		want string
	}{
		{name: "A+C without cleanup error", log: lineA + lineC, want: wantKVConflict},
		{name: "A+B+C minimal repro from GWKS-1284", log: lineA + linesB + lineC, want: wantKVConflict},
		{name: "full CPython chained _bootstrap traceback", log: fullChainedTraceback, want: wantKVConflict},
		{name: "full chained traceback with CRLF", log: strings.ReplaceAll(fullChainedTraceback, "\n", "\r\n"), want: wantKVConflict},
		{name: "A+C+B cleanup emitted after APIServer wrapper", log: lineA + lineC + linesB, want: wantKVConflict},
		{name: "A+B cleanup without APIServer wrapper", log: lineA + linesB, want: wantKVConflict},
		{name: "interleaved worker log inside cleanup traceback", log: interleavedWorker, want: wantKVConflict},
		{name: "Error in atexit._run_exitfuncs", log: atexitOld, want: wantKVConflict},
		{name: "Exception ignored in atexit callback", log: atexitPy312, want: wantKVConflict},
		{name: "Exception ignored in destructor", log: destructorIgnored, want: wantKVConflict},
		{name: "Exception ignored while finalizing (Python 3.13+)", log: finalizingPy313, want: wantKVConflict},
		{name: "chained exceptions inside exit cleanup (implicit)", log: chainedInsideCleanup, want: wantKVConflict},
		{name: "chained exceptions inside exit cleanup (direct cause)", log: directCauseInsideCleanup, want: wantKVConflict},
		{name: "vLLM logger-prefixed cleanup traceback", log: loggerPrefixedCleanup, want: wantKVConflict},
		{name: "application logger-prefixed cleanup traceback", log: appLoggerPrefixedCleanup, want: wantKVConflict},
		{name: "trailing SystemExit after A+B+C does not hijack RootCause", log: lineA + linesB + lineC + "(APIServer pid=1) SystemExit: 1\n", want: wantKVConflict},
		{name: "trailing ResourceWarning after A+B does not hijack RootCause", log: lineA + linesB + "ResourceWarning: unclosed file <_io.TextIOWrapper>\n", want: wantKVConflict},
		{
			name: "cleanup only above wrapper does not claim cleanup is root cause",
			log:  linesB + lineC,
			want: strings.TrimSpace(lineC),
		},
		{
			name: "lone cleanup PermissionError without earlier failure falls back to itself",
			log:  linesB,
			want: "(EngineCore pid=542) PermissionError: [Errno 13] Permission denied",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := enginelog.RootCause(tc.log); got != tc.want {
				t.Fatalf("RootCause = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRootCausePreservesGenuineStandalonePermissionError(t *testing.T) {
	const (
		permWithPath = "PermissionError: [Errno 13] Permission denied: '/models/qwen3/model.safetensors'"
		permGeneric  = "PermissionError: [Errno 13] Permission denied"
		wrapper      = "(APIServer pid=1) RuntimeError: Engine core initialization failed. See root cause above. Failed core proc(s): {}\n"
	)

	normalBootstrapPerm := strings.Join([]string{
		"(EngineCore pid=542) Process EngineCore:",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/lib/python3.12/multiprocessing/process.py", line 314, in _bootstrap`,
		"(EngineCore pid=542)     self.run()",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 42, in load_weights`,
		`(EngineCore pid=542)     with open(path, "rb") as f:`,
		"(EngineCore pid=542) " + permWithPath,
		strings.TrimSuffix(wrapper, "\n"),
	}, "\n") + "\n"

	earlierHandledThenPerm := strings.Join([]string{
		"(EngineCore pid=542) ValueError: optional cache backend unavailable, falling back",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 42, in load_weights`,
		`(EngineCore pid=542)     with open(path, "rb") as f:`,
		"(EngineCore pid=542) " + permWithPath,
		strings.TrimSuffix(wrapper, "\n"),
	}, "\n") + "\n"

	realPermThenCleanupPerm := strings.Join([]string{
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 42, in load_weights`,
		`(EngineCore pid=542)     with open(path, "rb") as f:`,
		"(EngineCore pid=542) " + permWithPath,
		"(EngineCore pid=542)     util._exit_function()",
		"(EngineCore pid=542)     os.kill(self.pid, sig)",
		"(EngineCore pid=542) " + permGeneric,
		strings.TrimSuffix(wrapper, "\n"),
	}, "\n") + "\n"

	earlierOtherWorkerCleanupThenRealPerm := strings.Join([]string{
		"(Worker_TP0 pid=550)     util._exit_function()",
		"(Worker_TP0 pid=550)     os.kill(self.pid, sig)",
		"(Worker_TP0 pid=550) " + permGeneric,
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 42, in load_weights`,
		`(EngineCore pid=542)     with open(path, "rb") as f:`,
		"(EngineCore pid=542) " + permWithPath,
	}, "\n") + "\n"

	normalChainedStartupPerm := strings.Join([]string{
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 18, in load_cache`,
		"(EngineCore pid=542)     raise ValueError('cache miss')",
		"(EngineCore pid=542) ValueError: cache miss",
		"(EngineCore pid=542) ",
		"(EngineCore pid=542) During handling of the above exception, another exception occurred:",
		"(EngineCore pid=542) ",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 42, in load_weights`,
		`(EngineCore pid=542)     with open(path, "rb") as f:`,
		"(EngineCore pid=542) " + permWithPath,
		strings.TrimSuffix(wrapper, "\n"),
	}, "\n") + "\n"

	threadCrashPerm := strings.Join([]string{
		"(EngineCore pid=542) ValueError: earlier handled warning",
		"(EngineCore pid=542) Exception ignored in thread started by: <function weight_loader at 0x7f1234567890>",
		"(EngineCore pid=542) Traceback (most recent call last):",
		`(EngineCore pid=542)   File "/usr/local/lib/python3.12/dist-packages/vllm/model_executor/model_loader/loader.py", line 42, in weight_loader`,
		`(EngineCore pid=542)     with open(path, "rb") as f:`,
		"(EngineCore pid=542) " + permWithPath,
		strings.TrimSuffix(wrapper, "\n"),
	}, "\n") + "\n"

	for _, tc := range []struct {
		name string
		log  string
		want string
	}{
		{
			name: "bare PermissionError",
			log:  permWithPath + "\n",
			want: permWithPath,
		},
		{
			name: "tagged standalone PermissionError",
			log:  "(EngineCore pid=542) " + permWithPath + "\n",
			want: "(EngineCore pid=542) " + permWithPath,
		},
		{
			name: "normal startup _bootstrap PermissionError above wrapper",
			log:  normalBootstrapPerm,
			want: permWithPath,
		},
		{
			name: "unframed PermissionError above wrapper",
			log:  "(EngineCore pid=542) " + permGeneric + "\n" + wrapper,
			want: permGeneric,
		},
		{
			name: "earlier handled ValueError then real PermissionError above wrapper",
			log:  earlierHandledThenPerm,
			want: permWithPath,
		},
		{
			name: "real startup PermissionError not overwritten by later cleanup PermissionError",
			log:  realPermThenCleanupPerm,
			want: permWithPath,
		},
		{
			name: "earlier cleanup from another worker does not taint real PermissionError",
			log:  earlierOtherWorkerCleanupThenRealPerm,
			want: "(EngineCore pid=542) " + permWithPath,
		},
		{
			name: "normal startup chained ValueError -> PermissionError above wrapper",
			log:  normalChainedStartupPerm,
			want: permWithPath,
		},
		{
			name: "background thread crash Exception ignored in thread started by is preserved",
			log:  threadCrashPerm,
			want: permWithPath,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := enginelog.RootCause(tc.log); got != tc.want {
				t.Fatalf("RootCause = %q, want %q", got, tc.want)
			}
		})
	}
}
