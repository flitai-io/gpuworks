package testenv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Workspaces on the fake runtime (ADR 0153): a workspace container
// ("gwws-<id>") serves the first of its published ports that is not port 22
// on the node's loopback with the engine handler (SetEngineHandler), and
// every other published port as a TCP echo (port 22 stands for sshd); StartContainer starts a stopped one again from the spec it was
// created with; Commit records an image. Files are not modelled.

// fakeWorkspaceState is what the fake keeps of one driver's workspaces.
type fakeWorkspaceState struct {
	mu     sync.Mutex
	specs  map[string]runtime.WorkloadSpec // container name -> spec it was created with
	echoes map[string][]net.Listener       // container name -> its echo listeners
	images map[string]bool                 // committed refs
}

// fakeWorkspaces holds each driver's workspace state; a driver has no field
// for it (its struct is at the file length budget).
var fakeWorkspaces sync.Map // *FakeDriver -> *fakeWorkspaceState

func (d *FakeDriver) workspaces() *fakeWorkspaceState {
	v, _ := fakeWorkspaces.LoadOrStore(d, &fakeWorkspaceState{specs: map[string]runtime.WorkloadSpec{},
		echoes: map[string][]net.Listener{}, images: map[string]bool{}})
	return v.(*fakeWorkspaceState)
}

// noteWorkspace records a workspace container's spec, starts the echoes of
// its published ports but the served one, and returns the served one's
// host port (0 for any other container).
func (d *FakeDriver) noteWorkspace(s runtime.WorkloadSpec) int {
	if !strings.HasPrefix(s.Name, proto.AppWorkspaceContainerPrefix) || len(s.PortBindings) == 0 {
		return 0
	}
	w := d.workspaces()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.specs[s.Name] = s
	for _, ln := range w.echoes[s.Name] {
		_ = ln.Close()
	}
	w.echoes[s.Name] = nil
	served := 0
	for _, b := range s.PortBindings {
		if served == 0 && b.Port != 22 {
			served = b.HostPort
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", b.HostPort))
		if err != nil {
			continue
		}
		w.echoes[s.Name] = append(w.echoes[s.Name], ln)
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
			}
		}()
	}
	return served
}

// PublishesPorts: the fake listens on WorkloadSpec.PortBindings.
func (d *FakeDriver) PublishesPorts() bool { return true }

// StartContainer starts a stopped workspace container again, from the spec
// it was created with.
func (d *FakeDriver) StartContainer(ctx context.Context, name string) error {
	if err := d.fail("StartContainer"); err != nil {
		return err
	}
	w := d.workspaces()
	w.mu.Lock()
	spec, ok := w.specs[name]
	w.mu.Unlock()
	st, err := d.Status(ctx, name)
	if err != nil {
		return err
	}
	if !ok || !st.Exists {
		return errors.New("no such container: " + name)
	}
	if st.Running {
		return nil
	}
	if err := d.Remove(ctx, name); err != nil {
		return err
	}
	_, err = d.Run(ctx, spec)
	return err
}

// Commit records ref as an image.
func (d *FakeDriver) Commit(_ context.Context, id, ref string, _ bool) error {
	if err := d.fail("Commit"); err != nil {
		return err
	}
	w := d.workspaces()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.images[ref] = true
	return nil
}

// WritableLayerSize is a small, fixed layer.
func (d *FakeDriver) WritableLayerSize(context.Context, string) (int64, error) { return 1 << 20, nil }
