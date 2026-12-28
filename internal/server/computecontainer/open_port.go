package computecontainer

import (
	"context"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// OpenPort is how the browser of login, a console session of c, gets to an HTTP
// port of compute container id: its address, and for a private one the ticket
// that lets it in.
func (s *Service) OpenPort(c Caller, login, id string, port int) (ccrow.ComputeContainer, dto.ComputeContainerPortOpen, error) {
	var out dto.ComputeContainerPortOpen
	cc, err := s.Allow(c, id, ActionOpenPort)
	if err != nil {
		return cc, out, err
	}
	p, ok := httpPort(cc, port)
	if !ok {
		return cc, out, notFound("port")
	}
	address, unavailable := s.Entry.Port(cc, p)
	if unavailable != "" {
		return cc, out, messages.NewProductError(unavailable, "the port has no address outside the container", nil)
	}
	if s.Store.ComputeContainerPolicy().Public(p) {
		return cc, dto.ComputeContainerPortOpen{URL: address}, nil
	}
	out.URL, out.Ticket = s.Entry.Ticket(cc, p, login)
	return cc, out, nil
}

func httpPort(cc ccrow.ComputeContainer, port int) (ccrow.Port, bool) {
	i := slices.IndexFunc(cc.Ports, func(p ccrow.Port) bool { return p.Port == port && p.Protocol == ccrow.PortHTTP })
	if i < 0 {
		return ccrow.Port{}, false
	}
	return cc.Ports[i], true
}

// PublicPort reports whether an HTTP port of compute container id is open to
// everybody; ccrow.ErrNotFound unless the compute container runs and declares
// it.
func (s *Service) PublicPort(id string, port int) (bool, error) {
	cc, err := s.Store.GetComputeContainerAcrossTenants(id)
	if err != nil {
		return false, err
	}
	p, ok := httpPort(cc, port)
	if !ok || cc.State != proto.ComputeContainerRunning {
		return false, ccrow.ErrNotFound
	}
	return s.Store.ComputeContainerPolicy().Public(p), nil
}

// assignEntryPorts gives the ports of running compute containers their ports of the
// site's pool.
func (s *Service) assignEntryPorts(ctx context.Context) {
	if s.EntryPool == (ccrow.PortRange{}) {
		return
	}
	var unserved []int
	if s.EntryUnserved != nil {
		unserved = s.EntryUnserved()
	}
	s.warn(ctx, "give the ports of compute containers their addresses", s.Store.AssignComputeContainerEntryPortsAcrossTenants(s.EntryPool, unserved))
}
