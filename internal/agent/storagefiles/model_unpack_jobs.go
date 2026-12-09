package storagefiles

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// ModelUnpacks belongs to the node's storage runtime. Each active job owns its
// timeout, staging directory and reader. Polls only observe it. Completed
// results are bounded and may be recovered by inspecting the published path.
type ModelUnpacks struct {
	mu     sync.Mutex
	jobs   map[string]*unpackJob
	closed bool
}

type unpackJob struct {
	storage       uint
	source, owner string
	total, read   atomic.Int64
	cancel        context.CancelFunc
	path          string
	err           error
	finished      time.Time
}

func (j *unpackJob) Write(p []byte) (int, error) { j.read.Add(int64(len(p))); return len(p), nil }

func (m *ModelUnpacks) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, j := range m.jobs {
		if j.finished.IsZero() {
			j.cancel()
		}
	}
}

func (m *ModelUnpacks) Request(p proto.ModelUnpackTarParams, svc *Service) (proto.ModelUnpackResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := filepath.Dir(p.Staging)
	source := filepath.Clean(p.Path)
	if p.JobID != "" {
		j := m.jobs[p.JobID]
		if j == nil || j.owner != owner || j.storage != p.StorageID || j.source != source {
			return proto.ModelUnpackResult{}, &proto.RPCError{Code: proto.ErrorModelUnpackJobGone, Message: "unpack status expired; inspect the destination or start again"}
		}
		return j.result(p.JobID)
	}
	active := 0
	var oldest string
	for id, j := range m.jobs {
		if j.finished.IsZero() {
			active++
			if j.owner == owner && j.source == source && j.storage == p.StorageID {
				return j.result(id)
			}
		} else if oldest == "" || j.finished.Before(m.jobs[oldest].finished) {
			oldest = id
		}
	}
	if m.closed || active >= 2 {
		return proto.ModelUnpackResult{}, &proto.RPCError{Code: proto.ErrorModelUnpackBusy, Message: "node is busy unpacking models"}
	}
	if len(m.jobs) >= 32 {
		delete(m.jobs, oldest)
	}
	if m.jobs == nil {
		m.jobs = make(map[string]*unpackJob)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	j := &unpackJob{storage: p.StorageID, source: source, owner: owner, cancel: cancel}
	id := filepath.Base(p.Staging)
	m.jobs[id] = j
	go func() {
		defer cancel()
		path, err := svc.unpackModelTar(ctx, p.StorageID, p.Path, p.Staging, j)
		m.mu.Lock()
		defer m.mu.Unlock()
		j.path, j.err, j.finished = path, err, time.Now()
	}()
	return j.result(id)
}

func (j *unpackJob) result(id string) (proto.ModelUnpackResult, error) {
	return proto.ModelUnpackResult{JobID: id, Path: j.path, ReadBytes: j.read.Load(), TotalBytes: j.total.Load()}, j.err
}
