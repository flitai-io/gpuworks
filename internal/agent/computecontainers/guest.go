package computecontainers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"gpuworks.ai/gpuworks/internal/agent/ccguest"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// guestProgram keeps the file every container runs as its init process
// (package ccguest): a copy of this agent's executable. It has one path for
// good, so that a container started again after an agent upgrade gets the new
// one; those that run keep the one they started with.
type guestProgram struct {
	executable string // to copy
	dir        func() (string, error)

	mu      sync.Mutex
	checked bool // the copy is this agent's
}

const guestFile = "guest"

// path is the file, brought up to date first.
func (g *guestProgram) path() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	dir, err := g.dir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, guestFile)
	if g.checked {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	same, err := sameContent(g.executable, path)
	if err != nil {
		return "", err
	}
	if !same {
		// Only when it differs: a running container holds on to a replaced file.
		if err := copyFile(g.executable, path, 0o755); err != nil {
			return "", err
		}
	}
	g.checked = true
	return path, nil
}

// sameContent reports whether file is there and has what want has.
func sameContent(want, file string) (bool, error) {
	a, err := os.Open(want)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer b.Close()
	x, y := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		n, errA := io.ReadFull(a, x)
		m, errB := io.ReadFull(b, y)
		if !bytes.Equal(x[:n], y[:m]) {
			return false, nil
		}
		if errA != nil || errB != nil {
			return ended(errA) && ended(errB), nil
		}
	}
}

func ended(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }

// copyFile puts a copy of from at to in one step.
func copyFile(from, to string, mode os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(to), filepath.Base(to)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Chmod(mode), out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), to)
}

// launchOf is the entrypoint and the command of the container: the platform's
// init, with what runs beside the SSH server. That is nothing unless the body
// asks for it, then the body's own words or the image's, combined as a runtime
// combines them.
//
// Of an image without an entrypoint the container has none either, because
// docker cannot take one away again when it commits (ImageCommandChanges).
func launchOf(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, image string) (entrypoint, cmd []string, err error) {
	inspector, ok := driver.(runtime.ImageInspector)
	if !ok {
		return nil, nil, &failure{proto.ErrorComputeContainerStart, "this node's runtime cannot tell what the image runs"}
	}
	in, err := inspector.InspectImage(ctx, image)
	if err != nil {
		return nil, nil, &failure{proto.ErrorComputeContainerStart, "read what the image runs: " + err.Error()}
	}
	var program []string
	if spec.RunProgram {
		program = slices.Concat(spec.Entrypoint, spec.Command)
		if len(spec.Entrypoint) == 0 {
			command := spec.Command
			if len(command) == 0 {
				command = in.Cmd
			}
			program = slices.Concat(in.Entrypoint, command)
		}
	}
	if cmd = ccguest.Command(program); len(in.Entrypoint) == 0 {
		return nil, cmd, nil
	}
	return cmd[:1], cmd[1:], nil
}

// watchProgram notes how the running container's program ended. The process ID
// is asked for once a start; reading its name costs next to nothing.
func (w *worker) watchProgram(ctx context.Context, driver runtime.Driver, name string) {
	if w.initPID == 0 {
		pid, err := driver.(runtime.InitPIDer).InitPID(ctx, name)
		if err != nil {
			return
		}
		w.initPID = pid
	}
	comm, err := os.ReadFile(filepath.Join(w.m.cfg.ProcRoot, strconv.Itoa(w.initPID), "comm"))
	if err != nil {
		w.initPID = 0 // the container just ended, or was started again
		return
	}
	w.programExit = nil
	if code, ended := ccguest.Ended(string(comm)); ended {
		w.programExit = &code
	}
}

// forgetProgram is for a container that does not run.
func (w *worker) forgetProgram() { w.initPID, w.programExit, w.limitsHidden = 0, nil, "" }

// showLimits has the running container see its own CPU and memory. A failure
// costs nothing but that, so it is logged once a start.
func (w *worker) showLimits(ctx context.Context, driver runtime.Driver, name string) {
	if w.initPID == 0 {
		return
	}
	shown, err := w.m.cfg.ShowLimits(w.initPID, stillInit(ctx, driver.(runtime.InitPIDer), name, w.initPID))
	if err != nil && !w.limitsWarned && ctx.Err() == nil {
		w.m.log.Warn("the compute container sees the CPU and memory of the whole machine", "compute_container", w.id, "err", err)
	}
	w.limitsWarned = err != nil
	switch {
	case !shown.Memory:
		w.limitsHidden = proto.ComputeContainerLimitsHiddenAll
	case !shown.CPU:
		w.limitsHidden = proto.ComputeContainerLimitsHiddenCPU
	default:
		w.limitsHidden = ""
	}
}
