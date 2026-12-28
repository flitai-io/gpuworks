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

var _ portgateway.Access = PortAccess{}

func portRefusal(err error) error {
	if errors.Is(err, ccrow.ErrNotFound) {
		return portgateway.ErrNotFound
	}
	return err
}

// Public reports whether t is open to everybody.
func (a PortAccess) Public(_ context.Context, t portgateway.Target) (bool, error) {
	public, err := a.Containers.PublicPort(t.Container, t.Port)
	return public, portRefusal(err)
}

// Behind is what holds a port of the pool.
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
