package computecontainers

import (
	"context"
	"errors"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/dirsize"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// measureTimeout bounds one compute container's disk measurement.
const measureTimeout = 10 * time.Minute

// measurer measures the disk use of one compute container at a time.
type measurer struct {
	mu      sync.Mutex
	current string
	cancel  context.CancelFunc
}

func (s *measurer) begin(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current, s.cancel = id, cancel
}

// interrupt cancels the measurement of compute container id, if one runs.
func (s *measurer) interrupt(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == id && s.cancel != nil {
		s.cancel()
	}
}

func (m *Manager) measureLoop() {
	tick := time.NewTicker(m.cfg.MeasureTick)
	defer tick.Stop()
	// at is when each compute container was last measured. walking closes when the
	// last volume walk returned: one that hangs in a dead mount is left
	// behind, and no other starts beside it.
	at := map[string]time.Time{}
	walking := make(chan struct{})
	close(walking)
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-tick.C:
		}
		for _, id := range m.IDs() {
			if last, ok := at[id]; ok && time.Since(last) < m.cfg.MeasureEvery {
				continue
			}
			if m.measureComputeContainer(id, &walking) {
				at[id] = time.Now()
			}
		}
	}
}

// measureComputeContainer measures one compute container with a container and
// hands the result to its worker; false when it was not measured.
func (m *Manager) measureComputeContainer(id string, walking *chan struct{}) bool {
	m.mu.Lock()
	w := m.workers[id]
	if w == nil || !w.exists || m.ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	spec := w.spec
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(m.ctx, measureTimeout)
	defer cancel()
	m.measure.begin(id, cancel)
	use := m.measureOne(ctx, spec, walking)
	if errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if w.exists {
		w.disk = use
		w.wake()
	}
	return true
}

func (m *Manager) measureOne(ctx context.Context, spec proto.ComputeContainer, walking *chan struct{}) (use diskUse) {
	if sizer, ok := m.cfg.Driver().(runtime.ContainerSizer); ok {
		if n, err := sizer.WritableLayerSize(ctx, ContainerName(spec.ID)); err == nil {
			use.system = &n
		} else if ctx.Err() == nil {
			m.log.Warn("compute container writable layer not measured", "compute_container", spec.ID, "err", err)
		}
	}
	for _, mount := range spec.Mounts {
		if !mount.Volume {
			continue
		}
		select {
		case <-*walking:
		case <-ctx.Done():
			return use
		}
		done := make(chan struct{})
		*walking = done
		var size int64
		var err error
		go func() {
			defer close(done)
			var dir string
			if dir, err = m.storageDir(mount, false, unknownUser); err == nil {
				size, err = dirsize.Bytes(ctx, dir)
			}
		}()
		select {
		case <-done:
			if err == nil {
				use.volume = &size
			} else if ctx.Err() == nil {
				m.log.Warn("compute container volume not measured", "compute_container", spec.ID, "err", err)
			}
		case <-ctx.Done():
		}
		break
	}
	return use
}
