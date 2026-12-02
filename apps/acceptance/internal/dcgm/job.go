// Package dcgm is the acceptance app's job dcgm-diag: NVIDIA DCGM's
// diagnostic (`dcgmi diag -r <level>`) on every GPU of the run, against a
// host engine the job starts inside its own container. DCGM refuses a diag
// over GPUs of different models, so the job runs one diag per model. Every
// test of the diag on every GPU becomes one check of the result.
package dcgm

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvidia"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Job is the job's name.
const Job = "dcgm-diag"

// Parameters.
const (
	paramLevel = "LEVEL"
	paramRepo  = "DCGM_REPO"
)

var params = []kit.Param{
	{Name: paramLevel, Type: kit.ParamEnum, Default: "2", Options: []string{"1", "2", "3", "4"}},
	{Name: paramRepo, Type: kit.ParamString, Default: DefaultRepo, Check: checkRepo},
}

func checkRepo(v string) error {
	if !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") || strings.ContainsAny(v, " \t\n") {
		return fmt.Errorf("want an http(s) URL of a directory holding the DCGM %s packages", Version)
	}
	return nil
}

// ParamTable is the parameters the job reads.
func ParamTable() []kit.Param { return params }

// Reason codes.
const (
	reasonFetch      = "DCGM_FETCH_FAILED"
	reasonInstall    = "DCGM_INSTALL_FAILED"
	reasonHostEngine = "DCGM_HOSTENGINE_FAILED"
	reasonRuntime    = "DCGM_RUNTIME_ERROR"
	reasonOutput     = "DCGM_OUTPUT_INVALID"
)

// Where the packages unpack to; DCGM's binaries find their modules and
// plugins by these absolute paths.
const (
	pluginDir  = "/usr/libexec/datacenter-gpu-manager-4/plugins"
	hostEngine = "/usr/bin/nv-hostengine"
	dcgmi      = "/usr/bin/dcgmi"
	enginePort = "5555"
)

// env is what the job runs with; tests replace every part.
type env struct {
	DataDir string
	Lookup  func(string) (string, bool)
	Prober  interface {
		Devices(ctx context.Context, lookup func(string) (string, bool)) ([]kit.Device, error)
	}
	// Install fetches and unpacks DCGM; nil is the real one.
	Install func(ctx context.Context, dataDir, repo string, logf func(string, ...any)) error
	// Engine starts the host engine and returns its stop; nil is the real
	// one.
	Engine func(ctx context.Context, logf func(string, ...any)) (func(), error)
	// Diag is the dcgmi command for a level over GPU IDs.
	Diag   func(level string, ids []int) kit.Command
	Runner kit.Runner
	Stdout io.Writer
	Now    func() time.Time
}

// Run runs the job once on the real tools.
func Run(ctx context.Context, dataDir string, stdout io.Writer) int {
	return run(ctx, env{
		DataDir: dataDir, Lookup: os.LookupEnv, Prober: nvidia.Prober{},
		Install: install, Engine: startEngine, Diag: diagCommand,
		Runner: kit.DefaultRunner, Stdout: stdout, Now: time.Now,
	})
}

func run(ctx context.Context, e env) int {
	rec := &kit.CheckedRecord{GPUs: []kit.HostDevice{}}
	sess, err := kit.Begin(e.DataDir, kit.AppName, Job, rec, &rec.Header, e.Stdout, e.Now, e.Lookup)
	if err != nil {
		fmt.Fprintf(e.Stdout, "[%s] %s: %v\n", kit.AppName, kit.ReasonRecordFailed, err)
		return kit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)
	values, err := kit.ReadParams(params, e.Lookup)
	if err != nil {
		return sess.Fail(kit.ReasonParamInvalid, kit.ErrorText(err))
	}
	rec.Params = values
	level := values.String(paramLevel)
	devices, err := e.Prober.Devices(ctx, e.Lookup)
	if err == nil && len(devices) == 0 {
		err = kit.ErrNoAccelerator
	}
	if err != nil {
		return sess.Fail(kit.ReasonNoAccelerator, err.Error())
	}
	rec.Backend = "nvidia"
	rec.GPUs = kit.HostDevices(e.Lookup, devices)
	if err := e.Install(ctx, e.DataDir, values.String(paramRepo), sess.Logf); err != nil {
		code := reasonInstall
		if strings.HasPrefix(err.Error(), "download") {
			code = reasonFetch
		}
		return sess.Fail(code, err.Error())
	}
	stop, err := e.Engine(ctx, sess.Logf)
	if err != nil {
		return sess.Fail(reasonHostEngine, err.Error())
	}
	defer stop()

	hostIndex := func(i int) int { return runkit.HostGPUIndex(e.Lookup, i) }
	var checks []runkit.Check
	for _, ids := range modelGroups(devices) {
		if ctx.Err() != nil {
			return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM")
		}
		cmd := e.Diag(level, ids)
		sess.Logf("exec %s %s", cmd.Path, strings.Join(cmd.Args, " "))
		var lines []string
		out, flush := sess.ToolOutput(func(l string) { lines = append(lines, l) })
		outcome := e.Runner.Run(ctx, cmd, out)
		flush()
		if outcome.Cancelled {
			return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM; the diagnostic was stopped")
		}
		if !outcome.Started {
			return sess.Fail(kit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
		}
		parsed, err := Parse([]byte(strings.Join(lines, "\n")))
		switch {
		case err != nil:
			checks = append(checks, nodeFailure(reasonOutput, fmt.Sprintf("dcgmi exited with %d without a diag report", outcome.ExitCode), ids, hostIndex))
		case parsed.RuntimeError != "":
			checks = append(checks, nodeFailure(reasonRuntime, parsed.RuntimeError, ids, hostIndex))
		default:
			checks = append(checks, Checks(parsed, hostIndex)...)
		}
	}
	res := runkit.Result{Verdict: kit.Verdict(checks), Checks: checks}
	failed := 0
	for _, c := range checks {
		if c.Status == runkit.CheckFail {
			failed++
		}
	}
	res.Headline = &runkit.Headline{Label: runkit.Text{EN: "Failed checks", ZH: "未通过的检查"}, Value: float64(failed)}
	return sess.Report(rec, res, fmt.Sprintf("level %s: %d checks, %d failed", level, len(checks), failed))
}

// nodeFailure is one failed check about the diag over ids as a whole.
func nodeFailure(code, message string, ids []int, hostIndex func(int) int) runkit.Check {
	var hosts []string
	for _, id := range ids {
		hosts = append(hosts, strconv.Itoa(hostIndex(id)))
	}
	return runkit.Check{ID: "dcgm_diag", Status: runkit.CheckFail, Entity: runkit.Node(), Code: code,
		Params: map[string]string{"message": kit.Clip(strings.TrimSpace(message)), "gpus": strings.Join(hosts, ",")},
		Title:  &runkit.Text{EN: "DCGM diagnostic", ZH: "DCGM 诊断"}}
}

// modelGroups splits the devices into groups of one model, each the DCGM
// GPU IDs (the container's indexes) in order, groups in order of their
// first GPU.
func modelGroups(devs []kit.Device) [][]int {
	var names []string
	groups := map[string][]int{}
	for _, d := range devs {
		if _, ok := groups[d.Name]; !ok {
			names = append(names, d.Name)
		}
		groups[d.Name] = append(groups[d.Name], d.Index)
	}
	out := make([][]int, 0, len(names))
	for _, n := range names {
		out = append(out, groups[n])
	}
	return out
}

func diagCommand(level string, ids []int) kit.Command {
	var s []string
	for _, id := range ids {
		s = append(s, strconv.Itoa(id))
	}
	// dcgmi warns about CUDA_VISIBLE_DEVICES, which only the host engine's
	// would matter for; the IDs name the GPUs.
	return kit.Command{Path: dcgmi, Args: []string{"diag", "-r", level, "-i", strings.Join(s, ","), "-j"},
		Env: kit.ToolEnv(os.Environ(), nil, "CUDA_VISIBLE_DEVICES")}
}

// install fetches the pinned packages into the app's data directory and
// unpacks them into the container. DCGM picks its diagnostic plugins by
// the CUDA version of the driver; only the CUDA 12 plugins are installed
// (they run on newer drivers), so the directories of newer CUDA versions
// point to them.
func install(ctx context.Context, dataDir, repo string, logf func(string, ...any)) error {
	if _, err := os.Stat(dcgmi); err == nil {
		return nil
	}
	paths, err := Fetcher{Dir: filepath.Join(dataDir, "tools", "dcgm", Version), Repo: strings.TrimRight(repo, "/"), Logf: logf}.Ensure(ctx)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if out, err := exec.CommandContext(ctx, "dpkg-deb", "-x", p, "/").CombinedOutput(); err != nil {
			return fmt.Errorf("unpack %s: %v: %s", filepath.Base(p), err, strings.TrimSpace(string(out)))
		}
	}
	for _, v := range []string{"cuda13", "cuda14"} {
		link := filepath.Join(pluginDir, v)
		if _, err := os.Lstat(link); err != nil {
			if err := os.Symlink("cuda12", link); err != nil {
				return fmt.Errorf("plugins for %s: %w", v, err)
			}
		}
	}
	logf("DCGM %s installed", Version)
	return nil
}

// startEngine starts nv-hostengine in the foreground on the loopback
// address of the container's network and waits for it to listen.
func startEngine(ctx context.Context, logf func(string, ...any)) (func(), error) {
	cmd := exec.Command(hostEngine, "-n", "-b", "127.0.0.1", "--port", enginePort, "--log-filename", "/tmp/nv-hostengine.log")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			stop()
			return nil, ctx.Err()
		}
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+enginePort, time.Second); err == nil {
			_ = c.Close()
			logf("nv-hostengine listening on 127.0.0.1:%s", enginePort)
			return stop, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	stop()
	tail, _ := os.ReadFile("/tmp/nv-hostengine.log")
	lines := strings.Split(strings.TrimSpace(string(tail)), "\n")
	return nil, fmt.Errorf("nv-hostengine did not listen within 30s: %s", lines[max(len(lines)-1, 0)])
}

// Kind is how the viewer shows the job's records.
func Kind() *kit.Kind {
	return kit.NewCheckedKind(Job, kit.Text{EN: "DCGM diagnostic", ZH: "DCGM 诊断"}, nil)
}
