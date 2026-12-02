// Package fio is the acceptance app's job storage-fio: sequential write,
// then sequential read, of one file of a bounded size in the instance's
// (or the app's) data directory with fio, held to the job's least
// throughputs. The file lives in a directory of the run's own and is
// removed when the run ends, cancelled or not. The job takes no GPU.
package fio

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Job is the job's name.
const Job = "storage-fio"

// Parameters.
const (
	paramTarget   = "TARGET"
	paramSizeMiB  = "SIZE_MIB"
	paramRuntime  = "RUNTIME"
	paramDirect   = "DIRECT"
	paramMinRead  = "MIN_READ_MBS"
	paramMinWrite = "MIN_WRITE_MBS"
)

// Targets: where in the container the compose file binds each data
// directory.
const (
	TargetInstance = "instance"
	TargetApp      = "app"
	InstanceMount  = "/instance"
)

var params = []kit.Param{
	{Name: paramTarget, Type: kit.ParamEnum, Default: TargetInstance, Options: []string{TargetInstance, TargetApp}},
	{Name: paramSizeMiB, Type: kit.ParamInt, Default: "1024", Min: kit.Bound(16), Max: kit.Bound(65536)},
	{Name: paramRuntime, Type: kit.ParamInt, Default: "60", Min: kit.Bound(5), Max: kit.Bound(1800)},
	{Name: paramDirect, Type: kit.ParamBool, Default: "true"},
	{Name: paramMinRead, Type: kit.ParamNumber, Default: "0", Min: kit.Bound(0), Max: kit.Bound(1000000)},
	{Name: paramMinWrite, Type: kit.ParamNumber, Default: "0", Min: kit.Bound(0), Max: kit.Bound(1000000)},
}

// ParamTable is the parameters the job reads.
func ParamTable() []kit.Param { return params }

// Codes.
const (
	codeReadLow   = "READ_THROUGHPUT_LOW"
	codeWriteLow  = "WRITE_THROUGHPUT_LOW"
	codeFioError  = "FIO_JOB_ERROR"
	codeNoSpace   = "STORAGE_NO_SPACE"
	reasonOutput  = "FIO_OUTPUT_INVALID"
	reasonScratch = "SCRATCH_DIR_FAILED"
	defaultBinary = "/opt/fio/fio"
)

type env struct {
	DataDir string
	// InstanceDir is where the instance's data directory is mounted.
	InstanceDir string
	Lookup      func(string) (string, bool)
	Binary      string
	Runner      kit.Runner
	Stdout      io.Writer
	Now         func() time.Time
	// FreeBytes reports the free space of a directory; nil is statfs.
	FreeBytes func(dir string) (uint64, error)
}

// Run runs the job once.
func Run(ctx context.Context, dataDir string, stdout io.Writer) int {
	return run(ctx, env{DataDir: dataDir, InstanceDir: InstanceMount, Lookup: os.LookupEnv, Binary: defaultBinary,
		Runner: kit.DefaultRunner, Stdout: stdout, Now: time.Now})
}

func freeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

func run(ctx context.Context, e env) int {
	rec := &kit.CheckedRecord{GPUs: []kit.HostDevice{}}
	sess, err := kit.Begin(e.DataDir, kit.AppName, Job, rec, &rec.Header, e.Stdout, e.Now, e.Lookup)
	if err != nil {
		fmt.Fprintf(e.Stdout, "[%s] %s: %v\n", kit.AppName, kit.ReasonRecordFailed, err)
		return kit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)
	v, err := kit.ReadParams(params, e.Lookup)
	if err != nil {
		return sess.Fail(kit.ReasonParamInvalid, kit.ErrorText(err))
	}
	rec.Params = v
	rec.Backend = "cpu"
	base := e.InstanceDir
	if v.String(paramTarget) == TargetApp {
		base = e.DataDir
	}
	size := int64(v.Int(paramSizeMiB)) << 20
	free := e.FreeBytes
	if free == nil {
		free = freeBytes
	}
	if avail, err := free(base); err == nil && avail < uint64(size+size/10) {
		c := runkit.Check{ID: "storage_space", Status: runkit.CheckFail, Entity: runkit.Node(), Code: codeNoSpace,
			Metrics: []runkit.Metric{{Name: "free", Value: float64(avail) / 1e6, Unit: "MB"}},
			Params:  map[string]string{"path": base, "min": kit.FormatNumber(float64(size+size/10) / 1e6)},
			Title:   &runkit.Text{EN: "Free space", ZH: "可用空间"}}
		return sess.Report(rec, runkit.Result{Verdict: runkit.VerdictFail, Checks: []runkit.Check{c}},
			fmt.Sprintf("%s has %d bytes free, the test needs %d", base, avail, size+size/10))
	}
	scratch := filepath.Join(base, ".acceptance-fio-"+sess.Run.ID)
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		return sess.Fail(reasonScratch, err.Error())
	}
	defer func() {
		if err := os.RemoveAll(scratch); err != nil {
			sess.Logf("remove %s: %v", scratch, err)
		}
	}()

	direct := "0"
	if v.Bool(paramDirect) {
		direct = "1"
	}
	args := []string{"--output-format=json", "--directory=" + scratch, "--filename=fio.dat",
		"--size=" + strconv.FormatInt(size, 10), "--bs=1M", "--ioengine=psync", "--direct=" + direct,
		"--end_fsync=1", "--runtime=" + v.String(paramRuntime),
		"--name=seq-write", "--rw=write", "--name=seq-read", "--rw=read", "--stonewall"}
	cmd := kit.Command{Path: e.Binary, Args: args, Env: os.Environ()}
	sess.Logf("exec %s %s", cmd.Path, strings.Join(args, " "))
	var lines []string
	out, flush := sess.ToolOutput(func(l string) { lines = append(lines, l) })
	outcome := e.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()
	if outcome.Cancelled {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM; fio was stopped and its file removed")
	}
	if !outcome.Started {
		return sess.Fail(kit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}
	rep, err := Parse([]byte(strings.Join(lines, "\n")))
	if err != nil {
		return sess.Fail(reasonOutput, fmt.Sprintf("fio exited with %d without its JSON report", outcome.ExitCode))
	}
	res := Judge(rep, base, number(v, paramMinWrite), number(v, paramMinRead))
	return sess.Report(rec, res, fmt.Sprintf("%s: verdict %s", base, res.Verdict))
}

func number(v kit.Values, name string) float64 {
	f, _ := strconv.ParseFloat(v.String(name), 64)
	return f
}

// Judge turns fio's report into the result: a write and a read check of
// the node, each throughput (MB/s, 10^6 bytes) held to its least value
// (0: no threshold), a job fio reports an error for failed. The headline
// is the read throughput.
func Judge(rep Report, path string, minWrite, minRead float64) runkit.Result {
	var checks []runkit.Check
	var readMBs *float64
	for _, side := range []struct {
		job, id, metric, code string
		title                 runkit.Text
		min                   float64
		read                  bool
	}{
		{"seq-write", "storage_write", "write_throughput", codeWriteLow, runkit.Text{EN: "Sequential write", ZH: "顺序写"}, minWrite, false},
		{"seq-read", "storage_read", "read_throughput", codeReadLow, runkit.Text{EN: "Sequential read", ZH: "顺序读"}, minRead, true},
	} {
		title := side.title
		c := runkit.Check{ID: side.id, Entity: runkit.Node(), Title: &title, Params: map[string]string{"path": kit.Clip(path)}}
		j, ok := rep.Job(side.job)
		if !ok || j.Error != 0 {
			c.Status, c.Code = runkit.CheckFail, codeFioError
			c.Params["errno"] = strconv.Itoa(j.Error)
			checks = append(checks, c)
			continue
		}
		bps, moved := j.WriteBps, j.WriteBytes
		if side.read {
			bps, moved = j.ReadBps, j.ReadBytes
		}
		mbs := bps / 1e6
		c.Metrics = []runkit.Metric{{Name: side.metric, Value: mbs, Unit: "MB/s"}, {Name: "bytes", Value: float64(moved), Unit: "B"}}
		checks = append(checks, kit.Threshold{Min: side.min}.Judge(c, side.code))
		if side.read {
			readMBs = &mbs
		}
	}
	res := runkit.Result{Verdict: kit.Verdict(checks), Checks: checks}
	if readMBs != nil {
		res.Headline = &runkit.Headline{Label: runkit.Text{EN: "Sequential read", ZH: "顺序读"}, Value: *readMBs, Unit: "MB/s"}
	}
	return res
}

// Kind is how the viewer shows the job's records.
func Kind() *kit.Kind {
	return kit.NewCheckedKind(Job, kit.Text{EN: "Storage throughput", ZH: "存储吞吐"}, nil)
}
