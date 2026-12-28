package enginelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fieldLog(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "field", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The captured start whose schedulers all raised while the HTTP server
// stayed up says so in the engine's own words, with the exception as its
// root cause. No other captured start, healthy or starved, and none of the
// repository's other SGLang logs says it.
func TestStartAbortedIsWhatSGLangSaysWhenAChildFailed(t *testing.T) {
	crashed := fieldLog(t, "sglang_ascend_nerdctl_schedulers_crashed.txt")
	aborted := func(dialect, text string) bool {
		_, ok := StartAborted(dialect, text)
		return ok
	}
	cause, ok := StartAborted(DialectSGLang, crashed)
	if !ok || cause != "RuntimeError: Unsupport run graph with different stream." {
		t.Fatalf("the crashed start: aborted=%v cause=%q", ok, cause)
	}
	if aborted(DialectVLLM, crashed) || aborted("", crashed) {
		t.Fatal("another dialect's output is read as SGLang's")
	}
	// Either statement alone is enough: the scheduler's, or the server's.
	for _, marker := range []string{"Scheduler hit an exception", "SIGQUIT received"} {
		var kept []string
		for _, line := range strings.Split(crashed, "\n") {
			if !strings.Contains(line, marker) {
				kept = append(kept, line)
			}
		}
		if !aborted(DialectSGLang, strings.Join(kept, "\n")) {
			t.Fatalf("without the %q lines the crashed start is not recognized", marker)
		}
	}

	logs, err := filepath.Glob(filepath.Join("testdata", "field", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	others, err := filepath.Glob(filepath.Join("testdata", "*sglang*"))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	// Captured starts that are aborted starts: each says it in the engine's
	// own words. The rest of the captures, healthy or starved, and the
	// repository's other logs, do not.
	abortedStarts := map[string]bool{
		"sglang_ascend_nerdctl_schedulers_crashed.txt": true,
		"sglang_cuda_docker_capture_assert.txt":        true,
	}
	for _, path := range append(logs, others...) {
		if abortedStarts[filepath.Base(path)] {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue // a directory
		}
		checked++
		if aborted(DialectSGLang, string(raw)) {
			t.Errorf("%s is read as an aborted start", path)
		}
	}
	if checked < 5 {
		t.Fatalf("only %d other logs were checked", checked)
	}
	// Prose about the same words is not the engine's statement.
	for _, line := range []string{
		"INFO the scheduler hit an exception last week, see the runbook",
		"echo 'SIGQUIT received' is what one child failed to print",
	} {
		if aborted(DialectSGLang, line) {
			t.Errorf("%q is read as an aborted start", line)
		}
	}
}

func TestStartAbortedIgnoresExitCleanupAndPreservesGenuinePermissionError(t *testing.T) {
	const (
		wantRuntime = "RuntimeError: Unsupport run graph with different stream."
		wantPerm    = "PermissionError: [Errno 13] Permission denied: '/models/qwen3/model.safetensors'"
	)

	withCleanup := strings.Join([]string{
		"[2026-12-25 14:00:00 TP0] Scheduler hit an exception: Traceback (most recent call last):",
		`  File "/usr/local/lib/python3.12/dist-packages/sglang/srt/managers/scheduler.py", line 210, in run_scheduler_process`,
		"    scheduler.event_loop_normal()",
		wantRuntime,
		"[2026-12-25 14:00:01] SIGQUIT received. sigterm_handler called because one child failed.",
		"Traceback (most recent call last):",
		`  File "/usr/lib/python3.12/multiprocessing/process.py", line 317, in _bootstrap`,
		"    util._exit_function()",
		`  File "/usr/lib/python3.12/multiprocessing/util.py", line 360, in _exit_function`,
		"    p._popen.terminate()",
		`  File "/usr/lib/python3.12/multiprocessing/popen_fork.py", line 58, in _send_signal`,
		"    os.kill(self.pid, sig)",
		"PermissionError: [Errno 13] Permission denied",
	}, "\n") + "\n"

	cause, ok := StartAborted(DialectSGLang, withCleanup)
	if !ok || cause != wantRuntime {
		t.Fatalf("with exit-cleanup traceback: aborted=%v cause=%q, want true / %q", ok, cause, wantRuntime)
	}

	genuinePerm := strings.Join([]string{
		"[2026-12-25 14:00:00 TP0] Scheduler hit an exception: Traceback (most recent call last):",
		`  File "/usr/local/lib/python3.12/dist-packages/sglang/srt/model_loader/loader.py", line 88, in load_weights`,
		`    with open(path, "rb") as f:`,
		wantPerm,
		"[2026-12-25 14:00:01] SIGQUIT received. sigterm_handler called because one child failed.",
	}, "\n") + "\n"

	cause, ok = StartAborted(DialectSGLang, genuinePerm)
	if !ok || cause != wantPerm {
		t.Fatalf("genuine PermissionError: aborted=%v cause=%q, want true / %q", ok, cause, wantPerm)
	}

	cleanupOnly := strings.Join([]string{
		"[2026-12-25 14:00:01] SIGQUIT received. sigterm_handler called because one child failed.",
		"Traceback (most recent call last):",
		`  File "/usr/lib/python3.12/multiprocessing/process.py", line 317, in _bootstrap`,
		"    util._exit_function()",
		`  File "/usr/lib/python3.12/multiprocessing/util.py", line 360, in _exit_function`,
		"    p._popen.terminate()",
		`  File "/usr/lib/python3.12/multiprocessing/popen_fork.py", line 58, in _send_signal`,
		"    os.kill(self.pid, sig)",
		"PermissionError: [Errno 13] Permission denied",
	}, "\n") + "\n"

	cause, ok = StartAborted(DialectSGLang, cleanupOnly)
	if !ok || cause != "" {
		t.Fatalf("exit-cleanup-only traceback: aborted=%v cause=%q, want true / empty", ok, cause)
	}
}
