package gpu

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

const (
	marsMetricsTimeout = 20 * time.Second

	marsCSVDeviceColumn   = "deviceId"
	marsCSVBDFColumn      = "bdfId"
	marsMemoryUsedColumn  = "utilization.vram.used [KB]"
	marsMemoryTotalColumn = "utilization.vram.total [KB]"
	marsUtilizationColumn = "utilization.GPU [%]"
	marsTemperatureColumn = "temperature.hotspot [C]"
)

func (p *MarsProber) Metrics(ctx context.Context) ([]Metric, error) {
	if _, err := p.lookup("ht-smi"); err != nil {
		return nil, fmt.Errorf("find ht-smi: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, marsMetricsTimeout)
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
	metrics := identifyMarsMetrics(string(raw), gpus)
	if len(metrics) == 0 {
		return nil, fmt.Errorf("ht-smi metrics name no card of the current inventory")
	}
	return metrics, nil
}

func identifyMarsMetrics(raw string, gpus []proto.GPUInfo) []Metric {
	metrics := parseMarsCSV(raw)
	if len(metrics) == 0 {
		return nil
	}
	bdfOf, ambiguous := marsCSVAddresses(raw)
	identities := make(map[int]proto.GPUInfo, len(gpus))
	ambiguousIdentity := make(map[int]bool)
	bdfCounts := make(map[string]int, len(gpus))
	uuids := make(map[string]int, len(gpus))
	for _, g := range gpus {
		if _, exists := identities[g.Index]; exists {
			ambiguousIdentity[g.Index] = true
		}
		identities[g.Index] = g
		if g.PCIeBDF != "" {
			bdfCounts[g.PCIeBDF]++
		}
		if g.UUID != "" {
			uuids[g.UUID]++
		}
	}
	result := metrics[:0]
	for _, m := range metrics {
		g, ok := identities[m.Index]
		if !ok || ambiguousIdentity[m.Index] || ambiguous[m.Index] || g.UUID == "" || uuids[g.UUID] != 1 || g.PCIeBDF == "" || bdfCounts[g.PCIeBDF] != 1 {
			continue
		}
		if bdfOf[m.Index] == "" || bdfOf[m.Index] != g.PCIeBDF {
			continue
		}
		m.UUID = g.UUID
		result = append(result, m)
	}
	return result
}

func marsCSVAddresses(raw string) (map[int]string, map[int]bool) {
	addresses := map[int]string{}
	ambiguous := map[int]bool{}
	lines := strings.Split(raw, "\n")
	headerIndex := -1
	for i, line := range lines {
		if strings.Contains(line, marsCSVDeviceColumn) {
			headerIndex = i
			break
		}
	}
	if headerIndex < 0 {
		return addresses, ambiguous
	}
	column := make(map[string]int)
	for i, name := range splitMarsCSVRow(lines[headerIndex]) {
		column[strings.TrimSpace(name)] = i
	}
	indexCol, ok := column[marsCSVDeviceColumn]
	if !ok {
		return addresses, ambiguous
	}
	bdfCol, ok := column[marsCSVBDFColumn]
	if !ok {
		return addresses, ambiguous
	}
	bdfIndexes := map[string]int{}
	for _, line := range lines[headerIndex+1:] {
		fields := splitMarsCSVRow(line)
		if len(fields) <= indexCol || len(fields) <= bdfCol {
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(fields[indexCol]), "GPU#"))
		if err != nil || index < 0 {
			continue
		}
		bdf := accelerator.NormalizeBDF(fields[bdfCol])
		if previous, seen := addresses[index]; seen && previous != bdf {
			ambiguous[index] = true
		}
		addresses[index] = bdf
		if bdf == "" {
			continue
		}
		if other, seen := bdfIndexes[bdf]; seen && other != index {
			ambiguous[index], ambiguous[other] = true, true
		} else {
			bdfIndexes[bdf] = index
		}
	}
	return addresses, ambiguous
}

func parseMarsCSV(out string) []Metric {
	lines := strings.Split(out, "\n")
	headerIndex := -1
	for i, line := range lines {
		if strings.Contains(line, marsCSVDeviceColumn) {
			headerIndex = i
			break
		}
	}
	if headerIndex < 0 {
		return nil
	}
	header := splitMarsCSVRow(lines[headerIndex])
	column := make(map[string]int, len(header))
	for i, name := range header {
		name = strings.TrimSpace(name)
		if _, exists := column[name]; exists {
			return nil
		}
		column[name] = i
	}
	deviceColumn, ok := column[marsCSVDeviceColumn]
	if !ok {
		return nil
	}
	bdfColumn, hasBDF := column[marsCSVBDFColumn]
	type row struct {
		metric Metric
		bdf    string
		valid  bool
	}
	byIndex := make(map[int]row)
	for _, line := range lines[headerIndex+1:] {
		fields := splitMarsCSVRow(line)
		if len(fields) <= deviceColumn {
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(fields[deviceColumn]), "GPU#"))
		if err != nil || index < 0 {
			continue
		}
		if len(fields) < len(header) {
			byIndex[index] = row{valid: false}
			continue
		}
		bdf := ""
		if hasBDF {
			bdf = accelerator.NormalizeBDF(fields[bdfColumn])
		}
		m := Metric{Index: index, Vendor: accelerator.VendorMars, Values: map[string]float64{}}
		valid := true
		for _, field := range []struct {
			column, name string
			nonnegative  bool
		}{
			{marsMemoryUsedColumn, "gpuworks_gpu_memory_used_bytes", true},
			{marsMemoryTotalColumn, "gpuworks_gpu_memory_total_bytes", true},
			{marsUtilizationColumn, "gpuworks_gpu_utilization", true},
			{marsTemperatureColumn, "gpuworks_gpu_temperature_celsius", false},
		} {
			fieldIndex, present := column[field.column]
			if !present {
				continue
			}
			v, validNumber := parseMarsMetric(fields[fieldIndex], field.nonnegative)
			if !validNumber {
				valid = false
				continue
			}
			if field.column == marsMemoryUsedColumn || field.column == marsMemoryTotalColumn {
				v *= 1024
			}
			if math.IsInf(v, 0) {
				valid = false
				continue
			}
			m.Values[field.name] = v
		}
		if previous, exists := byIndex[index]; exists {
			if previous.bdf != bdf || !previous.valid || !valid || !sameMarsMetricValues(previous.metric.Values, m.Values) {
				previous.valid = false
				byIndex[index] = previous
			}
			continue
		}
		byIndex[index] = row{metric: m, bdf: bdf, valid: valid}
	}
	order := make([]int, 0, len(byIndex))
	for index := range byIndex {
		order = append(order, index)
	}
	sort.Ints(order)
	metrics := make([]Metric, 0, len(order))
	for _, index := range order {
		r := byIndex[index]
		if r.valid && len(r.metric.Values) > 0 {
			metrics = append(metrics, r.metric)
		}
	}
	return metrics
}

func parseMarsMetric(value string, nonnegative bool) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || (nonnegative && v < 0) {
		return 0, false
	}
	return v, true
}

func sameMarsMetricValues(a, b map[string]float64) bool {
	if len(a) != len(b) {
		return false
	}
	for name, value := range a {
		if b[name] != value {
			return false
		}
	}
	return true
}

func splitMarsCSVRow(line string) []string {
	if strings.TrimSpace(line) == "" {
		return nil
	}
	return strings.Split(line, ",")
}
