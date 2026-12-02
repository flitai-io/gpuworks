package nccl

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

const appName = kit.AppName

// Reason codes of a communication run besides the shared ones.
const (
	reasonWrongValues  = "WRONG_VALUES"
	reasonWorldInvalid = "WORLD_INVALID"
	reasonBusBWLow     = "BUSBW_LOW"
	// reasonNotForced: nccl-nic saw NCCL use a transport other than the
	// network (P2P or SHM), so the run did not test the adapters.
	reasonNotForced = "TRANSPORT_NOT_NET"
	// reasonNoRDMA and reasonOneGPU make nccl-nic not applicable: no RDMA
	// adapter for TRANSPORT=ib, or fewer than two GPUs to talk.
	reasonNoRDMA = "NO_RDMA_DEVICE"
	reasonOneGPU = "SINGLE_GPU"
)

// Result is a run's record, result.json. In a multi-node run every process
// writes its own; World tells them apart and only rank 0's has the table.
type Result struct {
	kit.Header
	// Params is nil when the parameters were refused.
	Params *Params `json:"params"`
	World  World   `json:"world"`
	// GPUs are the devices visible to this process.
	GPUs []kit.Device `json:"gpus"`
	// Ranks are the devices nccl-tests reported using.
	Ranks              []RankDevice `json:"ranks"`
	Rows               []Row        `json:"rows"`
	OutOfBounds        *int64       `json:"out_of_bounds"`
	AvgBusBandwidthGBs *float64     `json:"avg_bus_bandwidth_gbs"`
	ToolVersion        string       `json:"tool_version,omitempty"`
	// Transport is what NCCL said its channels went through (NET/IB,
	// NET/Socket, P2P/..., SHM), for nccl-nic.
	Transport string   `json:"transport,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// jobEnv is what the job runs with; tests replace every part.
type jobEnv struct {
	Mode    Mode
	DataDir string
	Lookup  func(string) (string, bool)
	Testers []Tester
	Runner  kit.Runner
	Stdout  io.Writer
	Now     func() time.Time
	// SysRoot is where sysfs is ("/sys"); nccl-nic looks for RDMA
	// adapters in its class/infiniband.
	SysRoot string
}

// runTest is the job: read the parameters and the rank contract, find the
// GPUs, run the collective benchmark once and write the run record. It
// returns the job's exit code.
func runTest(ctx context.Context, env jobEnv) int {
	m := env.Mode
	rec := &Result{World: World{Size: 1}, GPUs: []kit.Device{}, Ranks: []RankDevice{}, Rows: []Row{}}
	sess, err := kit.Begin(env.DataDir, appName, m.Job, rec, &rec.Header, env.Stdout, env.Now, env.Lookup)
	if err != nil {
		fmt.Fprintf(env.Stdout, "[%s] %s: %v\n", appName, kit.ReasonRecordFailed, err)
		return kit.ExitError
	}
	sess.Logf("run %s", sess.Run.ID)

	p, err := readParams(m.ParamTable(), env.Lookup)
	if err != nil {
		return sess.Fail(kit.ReasonParamInvalid, kit.ErrorText(err))
	}
	rec.Params = &p
	w := World{Size: 1}
	if m.MultiNode {
		if w, err = readWorld(env.Lookup); err != nil {
			return sess.Fail(reasonWorldInvalid, err.Error())
		}
	}
	rec.World = w
	sess.Logf("parameters: %s, %s to %s bytes, %d iterations, data check %v; rank %d of %d",
		p.Test, p.MinBytes, p.MaxBytes, p.Iters, p.Check, w.Rank, w.Size)

	tester, devices, err := kit.SelectBackend(ctx, env.Testers)
	if err != nil {
		return sess.Fail(kit.ReasonNoAccelerator, err.Error())
	}
	rec.Backend = tester.Name()
	rec.GPUs = devices
	for _, d := range devices {
		sess.Logf("GPU %d: %s %s", d.Index, d.Name, d.UUID)
	}
	var force []string
	if m.ForceNet {
		if code, msg := netApplicable(env.SysRoot, p.Transport, len(devices)); code != "" {
			return notApplicable(sess, env.Lookup, code, msg)
		}
		force = forceNetEnv(p.Transport)
		sess.Logf("forcing NCCL onto its network transport: %s", strings.Join(force, " "))
	}
	if ctx.Err() != nil {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled before the tool started")
	}

	cmd := tester.Command(p, w, devices)
	if len(force) > 0 {
		cmd.Env = kit.ToolEnv(cmd.Env, force)
	}
	sess.Logf("exec %s %s", cmd.Path, strings.Join(cmd.Args, " "))
	parser := tester.NewParser()
	out, flush := sess.ToolOutput(parser.Line)
	outcome := env.Runner.Run(ctx, cmd, out)
	flush()
	rec.ToolExitCode = outcome.ExitCodePtr()
	if !outcome.Started {
		return sess.Fail(kit.ReasonToolStart, fmt.Sprintf("start %s: %v", cmd.Path, outcome.Err))
	}

	rep := parser.Report()
	rec.Ranks, rec.Rows = rep.Ranks, rep.Rows
	rec.OutOfBounds, rec.AvgBusBandwidthGBs = rep.OutOfBounds, rep.AvgBusBandwidthGBs
	rec.ToolVersion, rec.Notes = rep.Version, rep.Problems
	rec.Transport = transportSummary(rep.Transports)
	if outcome.Cancelled {
		return sess.End(kit.StatusCancelled, kit.ReasonCancelled, "cancelled by SIGTERM; the tool was stopped")
	}
	if outcome.Err != nil {
		return sess.Fail(kit.ReasonToolExit, outcome.Err.Error())
	}
	status, reason, message := judge(p, w, rep, outcome.ExitCode, m.ForceNet)
	if err := runkit.WriteResult(env.Lookup, resultFile(m, p, rep, status, reason)); err != nil {
		sess.Logf("write the platform result file: %v", err)
	}
	return sess.End(status, reason, message)
}

// netApplicable says why nccl-nic cannot test the node's network path
// (a code and a message), or "" when it can: TRANSPORT=ib needs an RDMA
// adapter in sysfs and its device files in the container, and any
// transport needs two GPUs to talk.
func netApplicable(sysRoot, transport string, gpus int) (string, string) {
	if gpus < 2 {
		return reasonOneGPU, fmt.Sprintf("%d GPU visible; NCCL only uses the network between two or more", gpus)
	}
	if transport != TransportIB {
		return "", ""
	}
	entries, err := os.ReadDir(filepath.Join(sysRoot, "class", "infiniband"))
	if err != nil || len(entries) == 0 {
		return reasonNoRDMA, "the node has no RDMA (InfiniBand/RoCE) adapter; TRANSPORT=socket tests the TCP path instead"
	}
	if _, err := os.Stat("/dev/infiniband"); err != nil {
		return reasonNoRDMA, "the node has RDMA adapters but /dev/infiniband is not in the container (the job needs the privileged grant)"
	}
	return "", ""
}

// forceNetEnv is what makes NCCL route every channel between GPUs of one
// node through its NET transport (docs: NCCL environment variables):
// NCCL_P2P_DISABLE=1 turns off direct GPU access over NVLink or PCIe and
// NCCL_SHM_DISABLE=1 the shared-memory path through host memory, which
// leaves the network transport for intra-node traffic. NCCL_NET picks
// InfiniBand/RoCE ("IB") or TCP ("Socket"); NCCL_DEBUG=INFO makes NCCL
// print the transport of each channel ("via NET/IB/0"), which the job
// checks.
func forceNetEnv(transport string) []string {
	env := []string{"NCCL_P2P_DISABLE=1", "NCCL_SHM_DISABLE=1", "NCCL_DEBUG=INFO"}
	if transport == TransportIB {
		return append(env, "NCCL_NET=IB", "NCCL_IB_DISABLE=0")
	}
	return append(env, "NCCL_NET=Socket", "NCCL_IB_DISABLE=1")
}

// notApplicable ends an nccl-nic run that cannot test the network path
// here: exit 0 with one check of the node that is not applicable.
func notApplicable(sess *kit.Session, lookup func(string) (string, bool), code, msg string) int {
	res := runkit.Result{Verdict: runkit.VerdictPass, Checks: []runkit.Check{{
		ID: "nccl_nic", Status: runkit.CheckNA, Entity: runkit.Node(), Code: code,
		Params: map[string]string{"message": kit.Clip(msg)},
		Title:  &runkit.Text{EN: "NCCL through the NICs", ZH: "NCCL 经网卡"}}}}
	if err := runkit.WriteResult(lookup, res); err != nil {
		sess.Logf("write the platform result file: %v", err)
	}
	return sess.End(kit.StatusPassed, code, "not applicable: "+msg)
}

// transportSummary names the transports NCCL reported, most used first.
func transportSummary(seen map[string]int) string {
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Slice(names, func(a, b int) bool {
		if seen[names[a]] != seen[names[b]] {
			return seen[names[a]] > seen[names[b]]
		}
		return names[a] < names[b]
	})
	return strings.Join(names, ", ")
}

// judge decides the run from the exit code and the output.
func judge(p Params, w World, rep TestReport, exitCode int, forceNet bool) (kit.Status, string, string) {
	wrongRows := 0
	for _, r := range rep.Rows {
		if r.wrongTotal() > 0 {
			wrongRows++
		}
	}
	oob := int64(0)
	if rep.OutOfBounds != nil {
		oob = *rep.OutOfBounds
	}
	switch {
	case exitCode != 0:
		msg := fmt.Sprintf("nccl-tests exited with %d", exitCode)
		if p.Check && (wrongRows > 0 || oob > 0) {
			msg += fmt.Sprintf(" with wrong values in %d sizes", max(int64(wrongRows), oob))
		} else if len(rep.Problems) > 0 {
			msg += ": " + rep.Problems[0]
		}
		return kit.StatusFailed, kit.ReasonToolExit, msg
	case p.Check && (wrongRows > 0 || oob > 0):
		return kit.StatusFailed, reasonWrongValues, fmt.Sprintf("wrong values in %d sizes", max(int64(wrongRows), oob))
	case w.Rank != 0:
		// Without MPI only rank 0 prints the table; the others' exit code
		// already carries the agreed result (errors are reduced over ranks).
		return kit.StatusPassed, "", fmt.Sprintf("rank %d of %d completed; the results table is in rank 0's record", w.Rank, w.Size)
	case len(rep.Rows) == 0 || (!rep.Concluded && rep.AvgBusBandwidthGBs == nil):
		// The closing line is new in nccl-tests 2.x; the footer's average
		// is printed by every version.
		return kit.StatusFailed, kit.ReasonOutputIncomplete, "nccl-tests ended without its results table"
	case forceNet && notNet(rep.Transports):
		return kit.StatusFailed, reasonNotForced, "NCCL used " + transportSummary(rep.Transports) + " instead of its network transport"
	case p.MinBusBWGBs > 0 && (rep.AvgBusBandwidthGBs == nil || *rep.AvgBusBandwidthGBs < p.MinBusBWGBs):
		got := 0.0
		if rep.AvgBusBandwidthGBs != nil {
			got = *rep.AvgBusBandwidthGBs
		}
		return kit.StatusFailed, reasonBusBWLow, fmt.Sprintf("average bus bandwidth %.2f GB/s is below %s GB/s", got, kit.FormatNumber(p.MinBusBWGBs))
	}
	msg := fmt.Sprintf("%s over %d GPUs", p.Test, len(rep.Ranks))
	if w.MultiNode() {
		msg += fmt.Sprintf(" on %d nodes", w.Size)
	}
	if rep.AvgBusBandwidthGBs != nil {
		msg += fmt.Sprintf(", average bus bandwidth %.2f GB/s", *rep.AvgBusBandwidthGBs)
	}
	if t := transportSummary(rep.Transports); t != "" {
		msg += " via " + t
	}
	return kit.StatusPassed, "", msg
}

// notNet reports whether NCCL used a transport other than its network one.
func notNet(seen map[string]int) bool {
	for t := range seen {
		if !strings.HasPrefix(t, "NET/") {
			return true
		}
	}
	return false
}
