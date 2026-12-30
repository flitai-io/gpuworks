package computecontainers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/modelsync"
	"gpuworks.ai/gpuworks/internal/agent/volumearchive"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Copying a data volume's files to another node. Either side works on a volume
// no compute container of its node runs with, opened the way its format opens
// it, and holds it for as long as the copy runs: a compute container that is
// started meanwhile fails and says why.

// volumeCopyMagic tells these archives from those of models and images.
const volumeCopyMagic = "GPUWORKS-VOLUME/1"

// copyKept is how long the outcome of an ended copy can be asked for.
const copyKept = time.Hour

// volumeCopies are the copies this node receives, by their transfer's ID.
type volumeCopies struct {
	mu   sync.Mutex
	byID map[string]*volumeCopy
}

type volumeCopy struct {
	volume string // its ID
	cancel context.CancelFunc
	bytes  atomic.Int64

	// Guarded by volumeCopies.mu.
	receiver *modelsync.Receiver
	status   proto.ComputeContainerVolumeCopyStatus
	ended    time.Time
}

func (c *volumeCopies) add(id string, one *volumeCopy) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, old := range c.byID {
		if !old.ended.IsZero() && time.Since(old.ended) > copyKept {
			delete(c.byID, key)
		}
	}
	if id == "" || c.byID[id] != nil {
		return fmt.Errorf("%q is not a new copy", id)
	}
	if c.byID == nil {
		c.byID = map[string]*volumeCopy{}
	}
	one.status.State = proto.ComputeContainerVolumeCopyRunning
	c.byID[id] = one
	return nil
}

func (c *volumeCopies) listens(one *volumeCopy, r *modelsync.Receiver) {
	c.mu.Lock()
	defer c.mu.Unlock()
	one.receiver = r
}

func (c *volumeCopies) end(one *volumeCopy, sum volumearchive.Summary, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	one.ended = time.Now()
	one.receiver = nil
	one.status = proto.ComputeContainerVolumeCopyStatus{State: proto.ComputeContainerVolumeCopyDone, Entries: sum.Entries, Bytes: sum.Bytes}
	if err != nil {
		one.status = proto.ComputeContainerVolumeCopyStatus{State: proto.ComputeContainerVolumeCopyFailed, Message: boundMessage(err.Error())}
	}
}

// cancelInto ends the copy into volume id, if there is one.
func (c *volumeCopies) cancelInto(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, one := range c.byID {
		if one.volume == id {
			one.cancel()
		}
	}
}

// VolumeCopy says how a copy to this node goes.
func (m *Manager) VolumeCopy(p proto.ComputeContainerVolumeCopyParams) proto.ComputeContainerVolumeCopyStatus {
	m.copies.mu.Lock()
	defer m.copies.mu.Unlock()
	one := m.copies.byID[p.TransferID]
	if one == nil {
		return proto.ComputeContainerVolumeCopyStatus{State: proto.ComputeContainerVolumeCopyUnknown}
	}
	status := one.status
	if status.State == proto.ComputeContainerVolumeCopyRunning {
		status.Bytes = one.bytes.Load()
	}
	return status
}

// VolumeReceiver connects a relayed source to the copy it sends.
func (m *Manager) VolumeReceiver(ctx context.Context, transferID string) (net.Conn, error) {
	m.copies.mu.Lock()
	one := m.copies.byID[transferID]
	var receiver *modelsync.Receiver
	if one != nil {
		receiver = one.receiver
	}
	m.copies.mu.Unlock()
	if receiver == nil {
		return nil, errors.New("no such copy of a data volume waits for its files")
	}
	return receiver.DialLocal(ctx)
}

// holdVolume opens a volume for a copy. release closes it; nothing else opens,
// moves or erases it meanwhile.
func (m *Manager) holdVolume(ctx context.Context, mount proto.ComputeContainerMount) (dir string, release func() error, err error) {
	id, err := volumeID(mount)
	if err != nil {
		return "", nil, err
	}
	format, err := m.volumeFormat(mount)
	if err != nil {
		return "", nil, err
	}
	if !m.volumes.begin(id) {
		return "", nil, fmt.Errorf("data volume %s is being copied or erased", id)
	}
	// Asked once it is held: a compute container that comes now finds it held.
	if user := m.volumeUser(id, true); user != "" {
		m.volumes.end(id)
		return "", nil, fmt.Errorf("compute container %s runs with data volume %s", user, id)
	}
	release = func() error {
		defer m.volumes.end(id)
		return format.close(context.WithoutCancel(ctx), mount)
	}
	if dir, err = format.open(ctx, mount, rootUser); err != nil {
		return "", nil, errors.Join(err, release())
	}
	return dir, release, nil
}

// ReceiveVolume makes an empty data volume and waits in the background for its
// files.
func (m *Manager) ReceiveVolume(p proto.ComputeContainerVolumeReceiveParams) (proto.ComputeContainerVolumeReceiveResult, error) {
	var out proto.ComputeContainerVolumeReceiveResult
	id, err := volumeID(p.Volume)
	if err != nil {
		return out, err
	}
	bind, advertise, err := modelsync.ListenAddrs(p.BindIP)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithCancel(m.ctx)
	one := &volumeCopy{volume: id, cancel: cancel}
	if err := m.copies.add(p.TransferID, one); err != nil {
		cancel()
		return out, err
	}
	fail := func(err error) (proto.ComputeContainerVolumeReceiveResult, error) {
		cancel()
		m.copies.end(one, volumearchive.Summary{}, err)
		return out, err
	}
	dir, release, err := m.holdVolume(ctx, p.Volume)
	if err != nil {
		return fail(err)
	}
	if err := refuseFiles(dir); err != nil {
		return fail(errors.Join(err, release()))
	}
	var sum volumearchive.Summary
	receiver, err := modelsync.StartReceiver(ctx, modelsync.ReceiveOptions{
		BindHost: bind, AdvertiseHosts: advertise, Token: p.Token, Magic: volumeCopyMagic,
		Progress: one.bytes.Store,
		Receive: func(ctx context.Context, r io.Reader) (err error) {
			if sum, err = volumearchive.Extract(ctx, r, dir); err != nil {
				return err
			}
			// The source hears "done" once the files are on the disk.
			return volumearchive.Sync(dir)
		},
	})
	if err != nil {
		return fail(errors.Join(err, release()))
	}
	m.copies.listens(one, receiver)
	context.AfterFunc(ctx, receiver.Stop) // it listens on after its context ended
	m.wg.Go(func() {
		defer cancel()
		_, err := receiver.Wait(context.WithoutCancel(ctx))
		m.copies.end(one, sum, errors.Join(err, release()))
	})
	return proto.ComputeContainerVolumeReceiveResult{Endpoints: receiver.Endpoints, Fingerprint: receiver.Fingerprint}, nil
}

// SendVolume sends a data volume's files, over raw when the server relays them.
func (m *Manager) SendVolume(ctx context.Context, p proto.ComputeContainerVolumeSendParams, raw net.Conn) (out proto.ComputeContainerVolumeSendResult, err error) {
	from, err := modelsync.LocalIP(p.SourceIP)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()
	dir, release, err := m.holdVolume(ctx, p.Volume)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, release()) }()
	var sum volumearchive.Summary
	write := func(w io.Writer) (err error) {
		sum, err = volumearchive.Write(ctx, w, dir)
		return err
	}
	if raw != nil {
		_, err = modelsync.SendOnConnWithMagic(ctx, raw, p.Token, p.Fingerprint, volumeCopyMagic, write)
	} else {
		_, err = modelsync.SendWithMagic(ctx, p.Endpoints, from, p.Token, p.Fingerprint, volumeCopyMagic, write)
		if p.AllowRelay && errors.Is(err, modelsync.ErrDirectUnavailable) {
			return proto.ComputeContainerVolumeSendResult{DirectDialError: err.Error()}, nil
		}
	}
	return proto.ComputeContainerVolumeSendResult{Entries: sum.Entries, Bytes: sum.Bytes}, err
}

// refuseFiles refuses a volume with anything in it: files are never mixed. The
// lost+found of a new disk goes when the disk is opened.
func refuseFiles(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("the data volume to copy to is not empty: it has %q", names[0])
}
