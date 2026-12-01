package apps

import (
	"slices"
	"strconv"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// identitySecret is the secret instance id verifies the entry's identity
// header with; empty without a deriver.
func (s *Service) identitySecret(id string) string {
	if s.identity == nil {
		return ""
	}
	return s.identity(id)
}

// EntryPorts is the entry port pool, in configuration order.
func (s *Service) EntryPorts() []int { return slices.Clone(s.entryPorts) }

// inPool reports whether port is one of the entry port pool.
func (s *Service) inPool(port int) bool {
	return port > 0 && slices.Contains(s.entryPorts, port)
}

// assignEntryPort gives a new instance in entry mode port a port of the
// pool when one is free. A full pool, or a failed write, leaves it without
// one: the instance runs, and opening it later tries again (EntryPortFor).
func (s *Service) assignEntryPort(row approw.Instance, mode string) approw.Instance {
	if mode != EntryPort || len(s.entryPorts) == 0 {
		return row
	}
	port, err := s.store.AssignAppEntryPort(row.ID, s.entryPorts)
	if err != nil {
		s.log.Warn("assign app entry port", "instance", row.ID, "err", err)
		return row
	}
	row.EntryPort = port
	return row
}

// EntryPortFor is the entry port instance id's web interface is served on,
// with what the entry needs to reach it. An instance holding no port of
// the pool (created while the pool was full or off, or the pool changed)
// is given one now. Refusals: APP_INSTANCE_NOT_FOUND,
// APP_ENTRY_NOT_PORT (its app's entry mode is not port),
// APP_ENTRY_NOT_CONFIGURED (the server has no pool),
// APP_ENTRY_PORTS_EXHAUSTED (every port is taken).
func (s *Service) EntryPortFor(id string) (EntryTarget, int, error) {
	row, err := s.instance(id)
	if err != nil {
		return EntryTarget{}, 0, err
	}
	target, err := s.readEntry(func() (approw.Instance, error) { return row, nil })
	if err != nil {
		return EntryTarget{}, 0, err
	}
	if target.Mode != EntryPort {
		return EntryTarget{}, 0, messages.NewProductError(messages.ErrorAppEntryNotPort,
			"instance "+row.Name+" is not opened on an entry port (entry mode "+target.Mode+")",
			map[string]any{"name": row.Name, "mode": target.Mode})
	}
	if len(s.entryPorts) == 0 {
		return EntryTarget{}, 0, messages.NewProductError(messages.ErrorAppEntryNotConfigured,
			"the server has no app entry ports (apps_listen in server.yaml)", nil)
	}
	port := row.EntryPort
	if !s.inPool(port) {
		if port, err = s.store.AssignAppEntryPort(row.ID, s.entryPorts); err != nil {
			return EntryTarget{}, 0, storeErr(id, err)
		}
	}
	if port == 0 {
		return EntryTarget{}, 0, messages.NewProductError(messages.ErrorAppEntryPortsExhausted,
			"every one of the "+strconv.Itoa(len(s.entryPorts))+" app entry ports is taken",
			map[string]any{"ports": len(s.entryPorts)})
	}
	return target, port, nil
}
