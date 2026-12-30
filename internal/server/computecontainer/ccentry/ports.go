package ccentry

import (
	"context"
	"errors"
	"net"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/tunnelerr"
)

// PortAccess answers the HTTP port gateway.
type PortAccess struct {
	Containers Containers
	Accounts   Accounts
}

var (
	_ portgateway.Access    = PortAccess{}
	_ portgateway.TCPAccess = PortAccess{}
)

func portRefusal(err error) error {
	if errors.Is(err, ccrow.ErrNotFound) {
		return portgateway.ErrNotFound
	}
	return err
}

// Guard is what stands before t.
func (a PortAccess) Guard(_ context.Context, t portgateway.Target) (portgateway.Guard, error) {
	public, passwordHash, err := a.Containers.PortGuard(t.Container, t.Port)
	return portgateway.Guard{Public: public, PasswordHash: passwordHash}, portRefusal(err)
}

// Allowed lets everybody in to a TCP port that is open.
func (a PortAccess) Allowed(_ context.Context, t portgateway.Target) error {
	return portRefusal(a.Containers.OpenTCPPort(t.Container, t.Port))
}

// Behind is what holds a port of a pool.
func (a PortAccess) Behind(_ context.Context, entry int) (portgateway.Target, error) {
	id, port, err := a.Accounts.ComputeContainerBehindEntryPortAcrossTenants(entry)
	return portgateway.Target{Container: id, Port: port}, portRefusal(err)
}

// Admit lets a console session use t while its account may.
func (a PortAccess) Admit(ctx context.Context, session string, t portgateway.Target) error {
	login, signedIn, err := a.Accounts.ConsoleLoginAcrossTenants(ctx, session)
	if err != nil {
		return err
	}
	if !signedIn {
		return portgateway.ErrDenied
	}
	_, err = a.Containers.Allow(computecontainer.CallerOf(login), t.Container, computecontainer.ActionOpenPort)
	if errors.Is(err, ccrow.ErrNotFound) || errors.Is(err, ccrow.ErrState) {
		return portgateway.ErrDenied
	}
	return err
}

// Open connects to t.
func (a PortAccess) Open(ctx context.Context, t portgateway.Target) (net.Conn, error) {
	conn, err := a.Containers.Dial(ctx, t.Container, t.Port)
	var refused interface{ TunnelCode() string }
	switch {
	case errors.Is(err, tunnelerr.ErrDataLaneUnavailable):
		return nil, errors.Join(portgateway.ErrRetry, err)
	case errors.As(err, &refused) && refused.TunnelCode() == proto.ErrorComputeContainerPortRefused:
		return nil, errors.Join(portgateway.ErrNothingListens, err)
	}
	return conn, err
}
