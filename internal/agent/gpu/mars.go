package gpu

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

// MarsProber implements the Mars HPCC backend via ht-smi.
//
// Observed on a Phytium S5000C-E Mars X203 linux/arm64 host (Kylin V11,
// kernel 4.19.90, 64 KiB pages) on 2026-12-30 with ht-smi 3.100.0 / 2.3.4,
// KMD 3.100.0, HPCC 3.8.2.5:
//   - `ht-smi -L` lists attached cards and marks unattached container slots
//     "Not Available(Mars Sysfs File Unaccessible)". The fixture in
//     testdata/ht-smi-x203-list.txt redacts the hardware UUID to
//     GPU-00000000-0000-4000-8000-000000000203 while keeping all other output
//     verbatim.
//   - `ht-smi -s`, `ht-smi --show-process`, `ht-smi topo -m`, and `ht-smi -o`
//     CSV report capacity, processes, topology, and per-card metrics.
//   - `ht-smi --show-version` reports `KMD` and `HPCC`.
type MarsProber struct {
	run      func(ctx context.Context, args ...string) (string, error)
	lookPath func(string) (string, error)
	readFile func(string) ([]byte, error)
	stat     func(string) (os.FileInfo, error)
	readDir  func(string) ([]os.DirEntry, error)
	hostRoot string
	platform func() accelerator.HostRuntime
	seen     cardBaseline
}

var _ Prober = (*MarsProber)(nil)

var (
	marsSysfsInaccessiblePattern = regexp.MustCompile(`(?i)^not\s+available\s*\(\s*mars\s+sysfs\s+file\s+unaccessible\s*\)$`)
	marsBDFPattern               = regexp.MustCompile(`^[0-9a-f]{4,}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$`)
	marsUUIDPattern              = regexp.MustCompile(`UUID:\s*([0-9A-Za-z-]+)`)
	marsReasonPattern            = regexp.MustCompile(`(?i)(?:\(|,)\s*reason:\s*([^,)]*)`)
)

type marsCardDetail struct {
	index            int
	memoryTotalBytes int64
}

type marsListRow struct {
	gpu          proto.GPUInfo
	inaccessible bool
}

type marsIdentity struct {
	bdf  string
	uuid string
}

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
	summary := map[string]marsCardDetail{}
	if summaryErr == nil {
		summary = parseMarsSummary(summaryOut)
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

func parseMarsListRows(out string) ([]marsListRow, int) {
	var rows []marsListRow
	rawRows := 0
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "GPU#") {
			continue
		}
		rawRows++
		fields := strings.Fields(trimmed)
		if len(fields) < 4 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(fields[0], "GPU#"))
		if err != nil {
			continue
		}
		name, bdf := fields[1], accelerator.NormalizeBDF(fields[2])
		if !marsBDFPattern.MatchString(bdf) {
			continue
		}
		rest := strings.Join(fields[3:], " ")
		if marsSysfsInaccessiblePattern.MatchString(rest) {
			rows = append(rows, marsListRow{
				gpu:          proto.GPUInfo{Index: idx, Name: name, PCIeBDF: bdf, Vendor: accelerator.VendorMars, ArchID: name},
				inaccessible: true,
			})
			continue
		}
		state := fields[3]
		gpu := proto.GPUInfo{
			Index: idx, Name: name, PCIeBDF: bdf, Vendor: accelerator.VendorMars,
			ArchID: name, UUID: parseMarsUUID(line),
		}
		code, evidence := marsHealth(state, line)
		SetCardFinding(&gpu, code, evidence)
		rows = append(rows, marsListRow{gpu: gpu})
	}
	return rows, rawRows
}

func validatedMarsList(out string) ([]proto.GPUInfo, bool) {
	rows, rawRows := parseMarsListRows(out)
	if rawRows != len(rows) {
		return nil, false
	}
	indexes := make(map[int]bool, len(rows))
	addresses := make(map[string]bool, len(rows))
	uuids := make(map[string]bool, len(rows))
	gpus := make([]proto.GPUInfo, 0, len(rows))
	for _, row := range rows {
		gpu := row.gpu
		if gpu.Index < 0 || indexes[gpu.Index] || addresses[gpu.PCIeBDF] {
			return nil, false
		}
		indexes[gpu.Index] = true
		addresses[gpu.PCIeBDF] = true
		if row.inaccessible {
			continue
		}
		if gpu.UUID == "" || uuids[gpu.UUID] {
			return nil, false
		}
		uuids[gpu.UUID] = true
		gpus = append(gpus, gpu)
	}
	sort.Slice(gpus, func(i, j int) bool { return gpus[i].Index < gpus[j].Index })
	return gpus, true
}

func parseMarsUUID(line string) string {
	match := marsUUIDPattern.FindStringSubmatch(line)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

func marsHealth(state, line string) (string, []accelerator.HealthField) {
	state = strings.TrimSpace(state)
	if state == "" || strings.EqualFold(state, "Available") {
		return "", nil
	}
	evidence := []accelerator.HealthField{{Name: "state", Value: state}}
	if match := marsReasonPattern.FindStringSubmatch(line); match != nil {
		if reason := strings.TrimSpace(match[1]); reason != "" {
			evidence = append(evidence, accelerator.HealthField{Name: "reason", Value: reason})
		}
	}
	return accelerator.HealthVendorFault, evidence
}

func parseMarsSummary(out string) map[string]marsCardDetail {
	cards := make(map[string]marsCardDetail)
	seenHeaders := make(map[string]bool)
	seenTotals := make(map[string]bool)
	ambiguous := make(map[string]bool)
	bdf := ""
	index := -1
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.HasPrefix(fields[0], "GPU#") {
			bdf = ""
			if len(fields) >= 3 {
				parsedIndex, err := strconv.Atoi(strings.TrimPrefix(fields[0], "GPU#"))
				if candidate := accelerator.NormalizeBDF(fields[2]); err == nil && parsedIndex >= 0 && marsBDFPattern.MatchString(candidate) {
					bdf, index = candidate, parsedIndex
					if seenHeaders[bdf] {
						ambiguous[bdf] = true
						delete(cards, bdf)
					}
					seenHeaders[bdf] = true
				}
			}
			continue
		}
		if bdf == "" {
			continue
		}
		key := strings.TrimSpace(strings.SplitN(line, ":", 2)[0])
		if key != "vram total" {
			continue
		}
		if seenTotals[bdf] {
			ambiguous[bdf] = true
			delete(cards, bdf)
		}
		seenTotals[bdf] = true
		if ambiguous[bdf] || len(fields) < 3 || fields[len(fields)-1] != "KB" {
			continue
		}
		kb, err := strconv.ParseInt(fields[len(fields)-2], 10, 64)
		if err != nil || kb <= 0 || kb > (1<<63-1)>>10 {
			continue
		}
		cards[bdf] = marsCardDetail{index: index, memoryTotalBytes: kb << 10}
	}
	return cards
}

func (p *MarsProber) DriverVersion(ctx context.Context) string {
	out, err := p.exec(ctx, "--show-version")
	if err != nil {
		return ""
	}
	return parseMarsVersionKey(out, "KMD")
}

func (p *MarsProber) Framework(ctx context.Context) (string, string) {
	out, err := p.exec(ctx, "--show-version")
	if err != nil {
		return "hpcc", ""
	}
	return "hpcc", parseMarsVersionKey(out, "HPCC")
}

func parseMarsVersionKey(out, wantKey string) string {
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.TrimSpace(key) == wantKey {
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
