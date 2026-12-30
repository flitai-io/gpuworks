package ccentry

import (
	"context"
	"net"
	"slices"
	"strconv"
	"sync"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// poolDoor listens on the ports of a pool.
type poolDoor struct {
	listeners
	pool serverconfig.PortPool
}

func (p *poolDoor) addr(port int) string {
	return net.JoinHostPort(p.pool.IP.String(), strconv.Itoa(port))
}

func (p *poolDoor) addrs() []string {
	var out []string
	for port := range p.pool.Ports() {
		out = append(out, p.addr(port))
	}
	return out
}

// entryPool is the pool for the ports of protocol, without those this server
// could not listen on.
func (p *poolDoor) entryPool(protocol string) ccrow.EntryPool {
	return ccrow.EntryPool{Protocol: protocol, First: p.pool.First, Last: p.pool.Last,
		Unserved: slices.DeleteFunc(slices.Collect(p.pool.Ports()), func(port int) bool { return !p.failed(p.addr(port)) })}
}

// doorState is where users reach the pool, by its first port.
func (p *poolDoor) doorState() *dto.ComputeContainerDoorState {
	return p.state(p.pool.Host, strconv.Itoa(p.pool.First), p.addrs())
}

// keepAll serves every port of the pool until ctx ends.
func (p *poolDoor) keepAll(ctx context.Context, serve func(net.Listener) error) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, addr := range p.addrs() {
		wg.Go(func() { p.keep(ctx, addr, serve) })
	}
}
