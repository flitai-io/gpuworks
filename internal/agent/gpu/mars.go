package gpu

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

// MarsProber implements the Mars HPCC backend via ht-smi.
//
// Observed on a Mars X203 linux/arm64 host (Kylin V11, kernel 4.19.90) on
// 2026-12-30 with ht-smi 3.100.0 / 2.3.4, KMD 3.100.0, HPCC 3.8.2.5:
//   - `ht-smi -L` lists attached cards and marks unattached container slots
//     "Not Available(Mars Sysfs File Unaccessible)".
//   - `ht-smi -s`, `ht-smi --show-process`, `ht-smi topo -m`, and `ht-smi -o`
//     CSV use the same schema as mx-smi 3.100.0.
//   - `ht-smi --show-version` reports `KMD` and `HPCC`.
type MarsProber struct {
	run      metaxCommandRunner
	lookPath func(string) (string, error)
	readFile func(string) ([]byte, error)
	stat     func(string) (os.FileInfo, error)
	readDir  func(string) ([]os.DirEntry, error)
	hostRoot string
	platform func() accelerator.HostRuntime
	seen     cardBaseline
}

var _ Prober = (*MarsProber)(nil)

var marsSysfsInaccessiblePattern = regexp.MustCompile(`(?i)^not\s+available\s*\(\s*mars\s+sysfs\s+file\s+unaccessible\s*\)$`)

func (p *MarsProber) Vendor() string { return accelerator.VendorMars }

func (p *MarsProber) lookup(name string) (string, error) {
	if p.lookPath != nil {
		return p.lookPath(name)
	}
	return lookCLI(name)
}

func (p *MarsProber) exec(ctx context.Context, args ...string) (string, error) {
	if p.run != nil {
		return p.run(ctx, args...)
	}
	out, err := RunVendorCLIStdout(ctx, nil, "ht-smi", args...)
	if err != nil {
		return "", fmt.Errorf("ht-smi %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func (p *MarsProber) read(path string) ([]byte, error) {
	if p.readFile != nil {
		return p.readFile(path)
	}
	return readTool(path)
}

func (p *MarsProber) inspect(path string) (os.FileInfo, error) {
	if p.stat != nil {
		return p.stat(path)
	}
	return lstatTool(path)
}

func (p *MarsProber) listDir(path string) ([]os.DirEntry, error) {
	if p.readDir != nil {
		return p.readDir(path)
	}
	return readDirTool(path)
}

func (p *MarsProber) matchesBaseline(gpus []proto.GPUInfo) bool {
	previous := p.seen.all()
	if previous == nil {
		return true
	}
	if len(previous) != len(gpus) {
		return false
	}
	for _, g := range gpus {
		old, ok := previous[g.Index]
		if !ok || old.PCIeBDF != g.PCIeBDF || old.UUID != g.UUID {
			return false
		}
	}
	return true
}

func validatedMarsList(out string) ([]proto.GPUInfo, bool) {
	return validatedMetaXListFor(out, accelerator.VendorMars, marsSysfsInaccessiblePattern)
}

func (p *MarsProber) Available() bool {
	if _, err := p.lookup("ht-smi"); err != nil {
		return false
	}
	out, err := p.exec(context.Background(), "-L")
	gpus, valid := validatedMarsList(out)
	return err == nil && valid && len(gpus) > 0
}

func (p *MarsProber) Probe(ctx context.Context) ([]proto.GPUInfo, error) {
	_, err := p.lookup("ht-smi")
	return probeCards(ctx, accelerator.VendorMars, p.hostRoot, err == nil, p.list, &p.seen)
}

func (p *MarsProber) list(ctx context.Context) ([]proto.GPUInfo, error) {
	out, err := p.exec(ctx, "-L")
	if err != nil {
		return nil, err
	}
	gpus, valid := validatedMarsList(out)
	if !valid || len(gpus) == 0 {
		return nil, fmt.Errorf("ht-smi returned an empty or invalid inventory")
	}
	driver := p.DriverVersion(ctx)
	summaryOut, summaryErr := p.exec(ctx, "-s")
	summary := map[string]metaxCardDetail{}
	if summaryErr == nil {
		summary = parseMetaXSummary(summaryOut)
	}
	missing := len(summary) != len(gpus)
	for i := range gpus {
		gpus[i].DriverVersion = driver
		if detail, ok := summary[gpus[i].PCIeBDF]; ok && detail.index == gpus[i].Index && detail.memoryTotalBytes > 0 {
			gpus[i].MemoryTotalBytes = detail.memoryTotalBytes
		} else {
			missing = true
		}
	}
	if summaryErr != nil || missing {
		slog.Warn("Mars memory capacity unavailable", "err", summaryErr)
		return nil, fmt.Errorf("Mars memory capacity unavailable")
	}
	return gpus, nil
}

func (p *MarsProber) DriverVersion(ctx context.Context) string {
	out, err := p.exec(ctx, "--show-version")
	if err != nil {
		return ""
	}
	return parseMetaXDriverVersion(out)
}

func (p *MarsProber) Framework(ctx context.Context) (string, string) {
	out, err := p.exec(ctx, "--show-version")
	if err != nil {
		return "hpcc", ""
	}
	return "hpcc", parseMarsFrameworkVersion(out)
}

func parseMarsFrameworkVersion(out string) string {
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.TrimSpace(key) == "HPCC" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (p *MarsProber) Topology(ctx context.Context) string {
	out, err := p.exec(ctx, "topo", "-m")
	if err != nil || strings.TrimSpace(out) == "" {
		return ""
	}
	return out
}

func (p *MarsProber) Metrics(ctx context.Context) ([]Metric, error) {
	if _, err := p.lookup("ht-smi"); err != nil {
		return nil, fmt.Errorf("find ht-smi: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, metaxMetricsTimeout)
	defer cancel()
	dir := ""
	if CLIsOnHost() {
		dir = filepath.Join(hostRoot, "tmp")
	}
	file, err := os.CreateTemp(dir, "gpuworks-ht-smi-*.csv")
	if err != nil {
		return nil, fmt.Errorf("create ht-smi output: %w", err)
	}
	localPath := file.Name()
	defer os.Remove(localPath)
	path := localPath
	if CLIsOnHost() {
		path = filepath.Join("/tmp", filepath.Base(localPath))
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("create ht-smi output: %w", err)
	}
	if _, err := p.exec(ctx, "-o", path, "--show-memory", "--show-usage", "--show-temperature"); err != nil {
		return nil, err
	}
	raw, err := p.read(path)
	if err != nil {
		return nil, fmt.Errorf("read ht-smi output: %w", err)
	}
	listing, err := p.exec(ctx, "-L")
	if err != nil {
		return nil, err
	}
	gpus, valid := validatedMarsList(listing)
	if !valid || len(gpus) == 0 {
		return nil, fmt.Errorf("ht-smi returned an empty or invalid metrics inventory")
	}
	if !p.matchesBaseline(gpus) {
		return nil, fmt.Errorf("Mars inventory changed since probe")
	}
	metrics := identifyMetaXMetricsFor(string(raw), gpus, accelerator.VendorMars)
	if len(metrics) == 0 {
		return nil, fmt.Errorf("ht-smi metrics name no card of the current inventory")
	}
	return metrics, nil
}

func (p *MarsProber) ComputeProcesses(ctx context.Context) ([]ComputeProcess, error) {
	before, err := p.exec(ctx, "-L")
	if err != nil {
		return nil, err
	}
	beforeCards, valid := validatedMarsList(before)
	if !valid || len(beforeCards) == 0 {
		return nil, fmt.Errorf("Mars process inventory is empty or invalid")
	}
	if !p.matchesBaseline(beforeCards) {
		return nil, fmt.Errorf("Mars inventory changed since probe")
	}
	out, err := p.exec(ctx, "--show-process")
	if err != nil {
		return nil, err
	}
	if !strings.Contains(out, "Process:") || !strings.Contains(out, "PID") || !strings.Contains(out, "End of Log") {
		return nil, fmt.Errorf("Mars process table is incomplete")
	}
	rows, err := parseMetaXProcesses(out)
	if err != nil {
		return nil, err
	}
	after, err := p.exec(ctx, "-L")
	if err != nil {
		return nil, err
	}
	afterCards, valid := validatedMarsList(after)
	if !valid {
		return nil, fmt.Errorf("Mars inventory is invalid after process query")
	}
	addresses := make(map[int]metaxIdentity, len(beforeCards))
	for _, card := range beforeCards {
		if _, exists := addresses[card.Index]; exists {
			return nil, fmt.Errorf("duplicate Mars device index %d", card.Index)
		}
		addresses[card.Index] = metaxIdentity{bdf: card.PCIeBDF, uuid: card.UUID}
	}
	if len(afterCards) != len(addresses) {
		return nil, fmt.Errorf("Mars inventory changed during process query")
	}
	seen := make(map[int]bool, len(afterCards))
	for _, card := range afterCards {
		identity, ok := addresses[card.Index]
		if !ok || seen[card.Index] || identity.bdf != card.PCIeBDF || identity.uuid != card.UUID {
			return nil, fmt.Errorf("Mars inventory changed during process query")
		}
		seen[card.Index] = true
	}
	procs := make([]ComputeProcess, 0, len(rows))
	for _, row := range rows {
		identity, ok := addresses[row.Index]
		if !ok || identity.bdf == "" {
			return nil, fmt.Errorf("Mars process references unmapped device index %d", row.Index)
		}
		procs = append(procs, ComputeProcess{
			PID:         row.PID,
			Name:        row.Name,
			PCIeBDF:     identity.bdf,
			MemoryBytes: row.MemoryBytes,
		})
	}
	return procs, nil
}
