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
// port of compute container id: its address, and for one that is not public the
// ticket that lets it in.
func (s *Service) OpenPort(c Caller, login, id string, port int) (ccrow.ComputeContainer, dto.ComputeContainerPortOpen, error) {
	var out dto.ComputeContainerPortOpen
	cc, err := s.Allow(c, id, ActionOpenPort)
	if err != nil {
		return cc, out, err
	}
	p, ok := declared(cc, port, ccrow.PortHTTP)
	if !ok {
		return cc, out, notFound("port")
	}
	address, unavailable := s.Entry.Port(cc, p)
	if unavailable != "" {
		return cc, out, messages.NewProductError(unavailable, "the port has no address outside the container", nil)
	}
	if s.Store.ComputeContainerPolicy().Visibility(p) == ccrow.VisibilityPublic {
		return cc, dto.ComputeContainerPortOpen{URL: address}, nil
	}
	out.URL, out.Ticket = s.Entry.Ticket(cc, p, login)
	return cc, out, nil
}

func declared(cc ccrow.ComputeContainer, port int, protocol string) (ccrow.Port, bool) {
	i := slices.IndexFunc(cc.Ports, func(p ccrow.Port) bool { return p.Port == port && p.Protocol == protocol })
	if i < 0 {
		return ccrow.Port{}, false
	}
	return cc.Ports[i], true
}

// PortGuard is what an HTTP port of compute container id asks of those who are
// not signed in to the console: nothing when it is public, the password of
// passwordHash when there is one, else they stay out. ccrow.ErrNotFound unless
// the compute container runs and declares the port.
func (s *Service) PortGuard(id string, port int) (public bool, passwordHash string, err error) {
	cc, err := s.Store.GetComputeContainerAcrossTenants(id)
	if err != nil {
		return false, "", err
	}
	p, ok := declared(cc, port, ccrow.PortHTTP)
	if !ok || cc.State != proto.ComputeContainerRunning {
		return false, "", ccrow.ErrNotFound
	}
	visibility := s.Store.ComputeContainerPolicy().Visibility(p)
	if visibility == ccrow.VisibilityPassword {
		passwordHash = p.PasswordHash
	}
	return visibility == ccrow.VisibilityPublic, passwordHash, nil
}

// OpenTCPPort is nil for a declared TCP port of a running compute container on a
// site that opens those to everybody, else ccrow.ErrNotFound.
func (s *Service) OpenTCPPort(id string, port int) error {
	cc, err := s.Store.GetComputeContainerAcrossTenants(id)
	if err != nil {
		return err
	}
	p, ok := declared(cc, port, ccrow.PortTCP)
	if !ok || cc.State != proto.ComputeContainerRunning || s.Store.ComputeContainerPolicy().Visibility(p) != ccrow.VisibilityPublic {
		return ccrow.ErrNotFound
	}
	return nil
}

// assignEntryPorts gives the ports of running compute containers their ports of the
// site's pools.
func (s *Service) assignEntryPorts(ctx context.Context) {
	for _, pool := range s.Entry.Pools() {
		s.warn(ctx, "give the ports of compute containers their addresses", s.Store.AssignComputeContainerEntryPortsAcrossTenants(pool), "protocol", pool.Protocol)
	}
}
