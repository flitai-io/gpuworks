package apps

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// How a workspace's ports are reached (ADR 0154): an http port through an
// entry port of the pool (its own origin, never the console's), assigned
// when it is first opened and released when the workspace stops; a tcp
// port through the platform's tunnel. Either way the stream reaches the
// port's host port on the node's loopback through the hub's tunnel.

// workspaceEntry is the workspace http port an entry port serves.
func (s *Service) workspaceEntry(port int) (EntryTarget, error) {
	wst, err := s.workspaceStore()
	if err != nil {
		return EntryTarget{}, approw.ErrNotFound
	}
	ws, p, err := wst.AppWorkspaceByEntryPort(port)
	if err != nil {
		return EntryTarget{}, err
	}
	return s.workspaceTarget(ws, p)
}

func (s *Service) workspaceTarget(ws approw.Workspace, p approw.WorkspacePort) (EntryTarget, error) {
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return EntryTarget{}, err
	}
	name := ws.InstanceID
	if inst, err := s.store.AppInstanceByID(ws.InstanceID); err == nil {
		name = inst.Name
	}
	return EntryTarget{
		ID: ws.ID, Name: name, NodeUUID: node.UUID, WebPort: p.HostPort, Generation: ws.Generation, Mode: EntryPort,
		Running:   ws.Desired == proto.WorkspaceDesiredRunning && (ws.State == proto.WorkspaceRunning || ws.State == proto.WorkspaceSnapshotting),
		Workspace: true, Owner: ws.InstanceID, PortName: p.Name,
	}, nil
}

// workspacePort is port name of ws, refused when it is not of protocol
// want (WORKSPACE_PORT_NOT_FOUND, WORKSPACE_PORT_PROTOCOL) or ws is not
// running (WORKSPACE_NOT_RUNNING) on a connected node
// (WORKSPACE_NODE_OFFLINE).
func (s *Service) workspacePort(ws approw.Workspace, name, want string) (approw.WorkspacePort, approw.Node, error) {
	var port *approw.WorkspacePort
	for i := range ws.Ports {
		if ws.Ports[i].Name == name {
			port = &ws.Ports[i]
		}
	}
	if port == nil {
		return approw.WorkspacePort{}, approw.Node{}, messages.NewProductError(messages.ErrorWorkspacePortNotFound,
			"workspace "+ws.ID+" has no port "+name, map[string]any{"id": ws.ID, "name": name})
	}
	if port.Protocol != want {
		return approw.WorkspacePort{}, approw.Node{}, messages.NewProductError(messages.ErrorWorkspacePortProtocol,
			"port "+name+" is "+port.Protocol+"; "+want+" is needed", map[string]any{"name": name, "protocol": port.Protocol, "want": want})
	}
	if ws.Desired != proto.WorkspaceDesiredRunning || (ws.State != proto.WorkspaceRunning && ws.State != proto.WorkspaceSnapshotting) {
		return approw.WorkspacePort{}, approw.Node{}, messages.NewProductError(messages.ErrorWorkspaceNotRunning,
			"workspace "+ws.ID+" is "+ws.State+"; it must run", map[string]any{"id": ws.ID, "state": ws.State})
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return approw.WorkspacePort{}, approw.Node{}, err
	}
	if !s.nodes.Online(node.UUID) {
		return approw.WorkspacePort{}, approw.Node{}, workspaceNodeOffline(ws.ID, node.Name)
	}
	return *port, node, nil
}

// WorkspaceEntryFor is the entry target and entry port serving http port
// name of workspace id (within scope), assigned now when it has none.
// Refusals: the port's (workspacePort), APP_ENTRY_NOT_CONFIGURED (the
// server has no pool), APP_ENTRY_PORTS_EXHAUSTED.
func (s *Service) WorkspaceEntryFor(scope, id, name string) (EntryTarget, int, error) {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return EntryTarget{}, 0, err
	}
	p, _, err := s.workspacePort(ws, name, approw.PortHTTP)
	if err != nil {
		return EntryTarget{}, 0, err
	}
	if len(s.entryPorts) == 0 {
		return EntryTarget{}, 0, messages.NewProductError(messages.ErrorAppEntryNotConfigured,
			"the server has no app entry ports (apps_listen in server.yaml)", nil)
	}
	port := p.EntryPort
	if !s.inPool(port) {
		if port, err = wst.AssignAppWorkspaceEntryPort(id, name, s.entryPorts); err != nil {
			if errors.Is(err, approw.ErrNotFound) {
				return EntryTarget{}, 0, workspaceNotFound(id)
			}
			return EntryTarget{}, 0, err
		}
	}
	if port == 0 {
		return EntryTarget{}, 0, messages.NewProductError(messages.ErrorAppEntryPortsExhausted,
			"every one of the "+strconv.Itoa(len(s.entryPorts))+" app entry ports is taken",
			map[string]any{"ports": len(s.entryPorts)})
	}
	p.EntryPort = port
	target, err := s.workspaceTarget(ws, p)
	return target, port, err
}

// WorkspaceTunnelTarget is where tcp port name of workspace id (within
// scope) is on its node: the node and the port's host port.
func (s *Service) WorkspaceTunnelTarget(scope, id, name string) (nodeUUID string, hostPort int, err error) {
	_, ws, err := s.workspace(scope, id)
	if err != nil {
		return "", 0, err
	}
	p, node, err := s.workspacePort(ws, name, approw.PortTCP)
	if err != nil {
		return "", 0, err
	}
	return node.UUID, p.HostPort, nil
}

// WorkspaceOrigin is the server's origin as the node of workspace id
// (within scope) recorded it when it was installed: where a URL the
// platform API hands an app points ("" when the node recorded none).
func (s *Service) WorkspaceOrigin(scope, id string) (string, error) {
	_, ws, err := s.workspace(scope, id)
	if err != nil {
		return "", err
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return "", err
	}
	return originOf(node.ServerURL), nil
}

// originOf is the scheme and host of the URL raw ("" when raw is not an
// absolute URL).
func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// WorkspaceTerminalTarget is the node and container a terminal into
// workspace id opens on, which must run.
func (s *Service) WorkspaceTerminalTarget(scope, id string) (nodeUUID, container string, err error) {
	_, ws, err := s.workspace(scope, id)
	if err != nil {
		return "", "", err
	}
	if ws.Desired != proto.WorkspaceDesiredRunning || (ws.State != proto.WorkspaceRunning && ws.State != proto.WorkspaceSnapshotting) {
		return "", "", messages.NewProductError(messages.ErrorWorkspaceNotRunning,
			"workspace "+ws.ID+" is "+ws.State+"; it must run", map[string]any{"id": ws.ID, "state": ws.State})
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return "", "", err
	}
	if !s.nodes.Online(node.UUID) {
		return "", "", workspaceNodeOffline(ws.ID, node.Name)
	}
	s.TouchWorkspace(ws.ID, ActivityTerminal)
	return node.UUID, proto.AppWorkspaceContainerPrefix + ws.ID, nil
}
