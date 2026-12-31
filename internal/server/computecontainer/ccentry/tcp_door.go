package ccentry

import (
	"context"
	"net"
	"sync"

	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// tcpDoor passes the connections to a pool of ports on to TCP ports.
type tcpDoor struct {
	poolDoor
	relay *portgateway.Relay
}

func (d *Doors) newTCPDoor(pool serverconfig.PortPool) *tcpDoor {
	return &tcpDoor{poolDoor: poolDoor{listeners: listeners{log: d.Log}, pool: pool},
		relay: portgateway.NewRelay(portgateway.RelayConfig{Access: PortAccess{Containers: d.containers, Accounts: d.Accounts}, Log: d.Log})}
}

func (t *tcpDoor) serve(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { t.relay.Watch(ctx) })
	t.keepAll(ctx, func(l net.Listener) error { return t.relay.Serve(ctx, l) })
}

func (t *tcpDoor) recheck(ctx context.Context, container string) { t.relay.Recheck(ctx, container) }
