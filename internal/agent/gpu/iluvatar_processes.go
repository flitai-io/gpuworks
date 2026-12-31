package gpu

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
)

type iluvatarProcessSample struct {
	outwaited bool // protected by processMu
	query     *privateVendorQuery
	processes []ComputeProcess
	began, at time.Time
	err       error
}

// ComputeProcesses lists processes and the cards they hold. A slow or
// shared query can confirm a process without confirming that another
// card is free; such an answer returns ErrPartialProcessList.
func (p *IluvatarProber) ComputeProcesses(ctx context.Context) ([]ComputeProcess, error) {
	asked := time.Now()
	wait := time.NewTimer(vendorCLITimeout)
	defer wait.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sample, prior, err := p.processListing()
		if err != nil {
			return nil, err
		}
		select {
		case <-sample.query.done:
			p.processMu.Lock()
			if p.pendingProcesses == sample {
				p.pendingProcesses = nil
			}
			p.processMu.Unlock()
			if !fresh(sample.at) {
				continue
			}
			return sample.result(ctx, asked)
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait.C:
			p.processMu.Lock()
			sample.outwaited = true
			p.processMu.Unlock()
			sample.query.outwaited()
			// A consistently slow driver may never answer during a
			// poll. Keep evidence of work, never an old all-clear.
			if prior != nil && prior.err == nil && len(prior.processes) > 0 && fresh(prior.at) {
				return prior.result(ctx, asked)
			}
			return nil, ErrCLIUnresponsive
		}
	}
}

func (s *iluvatarProcessSample) result(ctx context.Context, asked time.Time) ([]ComputeProcess, error) {
	if s.err != nil {
		return nil, s.err
	}
	RecordResultSpan(ctx, s.began, s.at)
	processes := slices.Clone(s.processes)
	var err error
	// Even an in-flight query could have read the cards before
	// this poll started. Preserve its evidence without freeing cards.
	if s.began.Before(asked) {
		err = ErrPartialProcessList
	}
	return processes, err
}

// Share an in-flight query. A listing completed before this poll might
// predate a new job, so always try a new read first. Only the first poll
// after a driver timeout can fall back to that observation.
func (p *IluvatarProber) processListing() (current, prior *iluvatarProcessSample, err error) {
	p.processMu.Lock()
	defer p.processMu.Unlock()
	if sample := p.pendingProcesses; sample != nil {
		select {
		case <-sample.query.done:
			p.pendingProcesses = nil
			if sample.outwaited {
				prior = sample
			}
		default:
			return sample, nil, nil
		}
	}
	cli, err := iluvatarCLI()
	if err != nil {
		return nil, nil, err
	}
	sample := &iluvatarProcessSample{}
	args := []string{"--query-compute-apps=pid,process_name,gpu_bus_id,used_gpu_memory", "--format=csv,noheader,nounits"}
	sample.query = cli.startPrivateQuery(args, func(out string, began, at time.Time, err error) {
		sample.began, sample.at, sample.err = began, at, err
		if err == nil {
			sample.processes, sample.err = parseIluvatarComputeProcesses(out)
		}
	})
	p.pendingProcesses = sample
	return sample, prior, nil
}

// ixsmi 5.0.0 prints an unquoted command line, including commas and
// quotes. Read the PID from the left and PCI address and memory from
// the right. A partial list must never release a previously held card.
func parseIluvatarComputeProcesses(out string) ([]ComputeProcess, error) {
	var procs []ComputeProcess
	for i, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		proc, err := iluvatarProcess(line)
		if err != nil {
			return nil, fmt.Errorf("ixsmi compute-apps row %d: %w", i+1, err)
		}
		procs = append(procs, proc)
	}
	return procs, nil
}

func iluvatarProcess(row string) (ComputeProcess, error) {
	fields := strings.Split(row, ",")
	n := len(fields)
	if n < 4 {
		return ComputeProcess{}, fmt.Errorf("incomplete row")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(fields[0]))
	if err != nil || pid <= 0 {
		return ComputeProcess{}, fmt.Errorf("invalid PID")
	}
	bdf := strings.TrimSpace(fields[n-2])
	if !iluvatarBDF.MatchString(bdf) {
		return ComputeProcess{}, fmt.Errorf("invalid PCI address")
	}
	value := strings.TrimSpace(fields[n-1])
	if value == "N/A" || value == "[N/A]" {
		value = "0"
	}
	memory, err := iluvatarMemoryBytes(value)
	if err != nil {
		return ComputeProcess{}, err
	}
	// Doctor and node reports display Name. Keep command arguments
	// (which can contain credentials) out of both reports and errors.
	words := strings.Fields(strings.Join(fields[1:n-2], ","))
	if len(words) == 0 {
		return ComputeProcess{}, fmt.Errorf("missing executable")
	}
	return ComputeProcess{PID: pid, Name: strings.Clone(filepath.Base(words[0])), PCIeBDF: accelerator.NormalizeBDF(bdf), MemoryBytes: memory}, nil
}
