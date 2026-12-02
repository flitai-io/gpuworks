package fio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// testdata/captured-psync-direct-1g.json was captured on a node: fio 3.41,
// psync, O_DIRECT, 1 GiB written then read on its data disk.
func TestParseCaptured(t *testing.T) {
	raw, _ := os.ReadFile(filepath.Join("testdata", "captured-psync-direct-1g.json"))
	// fio may print warnings first.
	rep, err := Parse(append([]byte("fio: some warning\n"), raw...))
	if err != nil || rep.Version != "fio-3.41" || len(rep.Jobs) != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
	w, _ := rep.Job("seq-write")
	r, _ := rep.Job("seq-read")
	if w.WriteBps != 466033777 || w.WriteBytes != 1<<30 || r.ReadBps != 446276734 || r.Error != 0 {
		t.Fatalf("write %+v read %+v", w, r)
	}
	res := Judge(rep, "/instance", 500, 400)
	raw2, _ := json.Marshal(runkit.Result{Schema: 1, Verdict: res.Verdict, Headline: res.Headline, Checks: res.Checks})
	apptest.Result(t, raw2)
	// 466 MB/s write is below 500; 446 MB/s read passes 400.
	if res.Verdict != "fail" || res.Checks[0].Status != "fail" || res.Checks[0].Code != codeWriteLow || res.Checks[0].Params["min"] != "500" ||
		res.Checks[1].Status != "pass" || res.Headline.Value != 446.276734 || res.Headline.Unit != "MB/s" {
		t.Fatalf("judge %+v", res)
	}
	if _, err := Parse([]byte("fio: failed to open")); !errors.Is(err, ErrNotOutput) {
		t.Fatalf("garbage %v", err)
	}
	failed := Report{Jobs: []JobResult{{Name: "seq-write", Error: 28}}}
	res = Judge(failed, "/data", 0, 0)
	if res.Checks[0].Code != codeFioError || res.Checks[0].Params["errno"] != "28" || res.Checks[1].Code != codeFioError {
		t.Fatalf("errors %+v", res)
	}
}

// The job writes its file in a directory of its own below the target and
// removes it; a directory without the space fails before fio runs.
func TestRunCleansUpAndChecksSpace(t *testing.T) {
	data, inst := t.TempDir(), t.TempDir()
	fixture, _ := filepath.Abs(filepath.Join("testdata", "captured-psync-direct-1g.json"))
	result := filepath.Join(t.TempDir(), "result.json")
	vars := map[string]string{runkit.EnvResultFile: result, "SIZE_MIB": "16"}
	var out bytes.Buffer
	// A fake fio: records its arguments, leaves a file where it was told
	// to write, prints the captured report.
	script := filepath.Join(t.TempDir(), "fio")
	argsFile := filepath.Join(t.TempDir(), "args")
	_ = os.WriteFile(script, []byte("#!/bin/sh\necho \"$@\" > "+argsFile+"\nfor a in \"$@\"; do case $a in --directory=*) touch \"${a#--directory=}/fio.dat\";; esac; done\ncat "+fixture+"\n"), 0o755)
	e := env{DataDir: data, InstanceDir: inst, Lookup: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
		Binary: script, Runner: kit.Runner{Grace: time.Second, Drain: time.Second}, Stdout: &out, Now: time.Now,
		FreeBytes: func(string) (uint64, error) { return 1 << 40, nil }}
	if code := run(context.Background(), e); code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), "--directory="+inst+"/.acceptance-fio-") || !strings.Contains(string(args), "--size=16777216") || !strings.Contains(string(args), "--direct=1") {
		t.Fatalf("args %s", args)
	}
	if left, _ := filepath.Glob(filepath.Join(inst, ".acceptance-fio-*")); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
	raw, _ := os.ReadFile(result)
	if r := apptest.Result(t, raw); r.Verdict != "pass" {
		t.Fatalf("result %s", raw)
	}

	vars["TARGET"] = "app"
	e.FreeBytes = func(string) (uint64, error) { return 1 << 20, nil }
	if code := run(context.Background(), e); code != kit.ExitFailed {
		t.Fatalf("no space: exit %d", code)
	}
	raw, _ = os.ReadFile(result)
	if r := apptest.Result(t, raw); r.Verdict != "fail" || r.Checks[0].Code != codeNoSpace {
		t.Fatalf("no space %s", raw)
	}
}
