package computecontainer

import (
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Stop stops a compute container; one that waits for cards leaves the queue.
func (s *Service) Stop(c Caller, id string) (ccrow.ComputeContainer, error) {
	return s.change(c, id, ActionStop, func(t TenantWrites, _ ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		return t.StopComputeContainer(id, "", "")
	})
}

// Restart starts the container again with the cards it holds.
func (s *Service) Restart(c Caller, id string) (ccrow.ComputeContainer, error) {
	return s.change(c, id, ActionRestart, func(t TenantWrites, cc ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		if err := s.hostOpen(cc.Privileged); err != nil {
			return cc, err
		}
		return t.RestartComputeContainer(id)
	})
}

// Delete removes the container and its files; its data volume and saved
// images stay. It reports whether it is gone already.
func (s *Service) Delete(c Caller, id string) (gone bool, err error) {
	_, err = s.change(c, id, ActionDelete, func(t TenantWrites, cc ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		var err error
		gone, err = t.DeleteComputeContainer(id)
		return cc, err
	})
	return gone, err
}

// Save saves the container as an image named name.
func (s *Service) Save(c Caller, id, name string) (ccrow.ComputeContainer, error) {
	if err := checkName("name", name); err != nil {
		return ccrow.ComputeContainer{}, err
	}
	most := s.Store.ComputeContainerPolicy().MaxSavedImages
	return s.change(c, id, ActionSave, func(t TenantWrites, _ ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		return t.RequestComputeContainerSnapshot(id, name, most)
	})
}

// Keep puts the idle stop off for hours, at most the site's limit.
func (s *Service) Keep(c Caller, id string, hours int) (ccrow.ComputeContainer, error) {
	if hours < 1 || hours > s.Store.ComputeContainerPolicy().MaxKeepHours {
		return ccrow.ComputeContainer{}, invalid("hours", ReasonRange)
	}
	until := s.Now().UTC().Add(time.Duration(hours) * time.Hour)
	return s.change(c, id, ActionKeep, func(t TenantWrites, _ ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		return t.KeepComputeContainerUntil(id, &until)
	})
}

// AddPort declares a port; the container needs no restart.
func (s *Service) AddPort(c Caller, id string, req dto.ComputeContainerPortRequest) (ccrow.ComputeContainer, error) {
	p, err := Port(req)
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	if err := publicAllowed(s.Store.ComputeContainerPolicy(), p); err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return s.change(c, id, ActionPorts, func(t TenantWrites, _ ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		return t.AddComputeContainerPort(id, p)
	})
}

// RemovePort takes a declared port back.
func (s *Service) RemovePort(c Caller, id string, port int) (ccrow.ComputeContainer, error) {
	return s.change(c, id, ActionPorts, func(t TenantWrites, _ ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		return t.RemoveComputeContainerPort(id, port)
	})
}

// SetPortVisibility opens a port to everyone, to whoever knows password, or to
// its owner only.
func (s *Service) SetPortVisibility(c Caller, id string, port int, visibility, password string) (ccrow.ComputeContainer, error) {
	return s.change(c, id, ActionPorts, func(t TenantWrites, cc ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		for _, p := range cc.Ports {
			if p.Port != port {
				continue
			}
			changed, err := Port(dto.ComputeContainerPortRequest{Port: p.Port, Name: p.Name, Protocol: p.Protocol, Visibility: visibility, Password: password})
			if err != nil {
				return cc, err
			}
			if err := publicAllowed(s.Store.ComputeContainerPolicy(), changed); err != nil {
				return cc, err
			}
			return t.SetComputeContainerPortVisibility(id, port, changed.Visibility, changed.PasswordHash)
		}
		return cc, notFound("port")
	})
}

// change checks that c may do a to compute container id and does it.
func (s *Service) change(c Caller, id string, a Action, do func(TenantWrites, ccrow.ComputeContainer) (ccrow.ComputeContainer, error)) (ccrow.ComputeContainer, error) {
	cc, err := s.Allow(c, id, a)
	if err != nil {
		return cc, err
	}
	out, err := do(c.Writes(cc.TenantID), cc)
	return out, refusal(cc, err)
}
