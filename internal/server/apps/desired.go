package apps

import (
	"errors"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// planned is an instance's desired state, and why its image's pull could
// not be planned (nil when it was, or needs none).
type planned struct {
	spec    proto.AppDesiredState
	pullErr error
}

// desired assembles inst's complete desired state: rendered from its app's
// file, the gateway key opened, and the image's pull planned for its node
// when it runs; consoleURL is ${GPUWORKS_CONSOLE_URL} as its node knows it
// (approw.Node.ServerURL). A file that does not resolve is an
// APP_SPEC_UNRESOLVED error; a pull no source rule allows leaves the
// candidates empty beside a usable spec.
func (s *Service) desired(inst approw.Instance, consoleURL string) (planned, error) {
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return planned{}, err
	}
	var key string
	if res := spec.Resident(); res != nil && res.Gateway {
		if key, err = s.store.AppGatewayKey(inst.ID); err != nil {
			return planned{}, err
		}
	}
	out, err := render(app, spec, inst, renderSecrets{key: key, identity: s.identitySecret(inst.ID), callToken: s.callToken(inst), platformToken: s.platformToken(inst), consoleURL: consoleURL})
	if err != nil {
		return planned{}, err
	}
	if !out.Running || s.plan == nil || strings.TrimSpace(out.Image) == "" {
		return planned{spec: out}, nil
	}
	candidates, pullErr := s.plan(inst.NodeID, out.Image, s.store.ImageCopies(out.Image, spec.ImageSourcesFor(out.Image)))
	out.ImagePullCandidates = candidates
	return planned{spec: out, pullErr: pullErr}, nil
}

// NodeAppStates is the Apps of a node's full desired state: one indexed read
// of the node's instances, each rendered. An instance that cannot be
// rendered is left out and logged (the node then removes its container); the
// node keeps running the rest. The caller sends them only to an agent that
// runs apps, and clears the sandbox for one that cannot give it.
func (s *Service) NodeAppStates(nodeID uint) ([]proto.AppDesiredState, error) {
	rows, err := s.store.AppInstancesForNode(nodeID)
	if err != nil {
		return nil, err
	}
	var consoleURL string
	if len(rows) > 0 {
		node, err := s.store.AppNodeByID(nodeID)
		if err != nil && !errors.Is(err, approw.ErrNotFound) {
			return nil, err
		}
		consoleURL = node.ServerURL
	}
	out := make([]proto.AppDesiredState, 0, len(rows))
	for _, row := range rows {
		if row.State == approw.StateJobsOnly {
			continue // no container: an app with only jobs
		}
		p, err := s.desired(row, consoleURL)
		if err != nil {
			s.log.Warn("app instance left out of its node's desired state", "app", row.ID, "err", err)
			// As push records it: the instance reads failed with the code
			// (APP_GRANT_MISSING, APP_SPEC_UNRESOLVED), not a bare stop.
			if _, setErr := s.store.SetAppServerState(row.ID, proto.AppFailed, renderFailureCode(err), err.Error()); setErr != nil {
				s.log.Warn("record an app instance's failure", "app", row.ID, "err", setErr)
			}
			continue
		}
		if p.pullErr != nil {
			// Sent without candidates: the node reports the pull failure.
			s.log.Warn("no allowed pull source for app image", "app", row.ID, "image", p.spec.Image, "err", p.pullErr)
		}
		out = append(out, p.spec)
	}
	return out, nil
}

// push sends one instance's desired state to its node. An offline node's
// instance reads node_offline; one whose node returned reads pending again
// (the reconnect's full desired state carries it). A file that does not
// resolve, or an image no rule lets the node pull, is recorded as the
// instance's failure.
func (s *Service) push(id string) error {
	inst, err := s.store.AppInstanceByID(id)
	if errors.Is(err, approw.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	node, err := s.store.AppNodeByID(inst.NodeID)
	if err != nil {
		return err
	}
	if _, spec, err := s.ofInstance(inst); err == nil && spec.Resident() == nil {
		return s.pushJobsOnly(inst, node.UUID, s.nodes.NodeCaps(node.UUID))
	}
	if !s.nodes.Online(node.UUID) {
		_, err := s.store.SetAppServerState(inst.ID, approw.StateNodeOffline, "", "")
		return err
	}
	caps := s.nodes.NodeCaps(node.UUID)
	if !hasCap(caps, proto.CapApps) {
		return nil
	}
	p, err := s.desired(inst, node.ServerURL)
	if err != nil {
		_, setErr := s.store.SetAppServerState(inst.ID, proto.AppFailed, renderFailureCode(err), err.Error())
		return setErr
	}
	if p.pullErr != nil {
		_, err := s.store.SetAppServerState(inst.ID, proto.AppFailed, proto.ErrorAppImagePull, p.pullErr.Error())
		return err
	}
	fitCaps(&p.spec, caps)
	return s.nodes.PushToNode(node.UUID, proto.StateUpdate{Apps: []proto.AppDesiredState{p.spec}})
}

// renderFailureCode is the code an instance that cannot be rendered fails
// with: the product error's (APP_GRANT_MISSING, ...), else
// APP_SPEC_UNRESOLVED.
func renderFailureCode(err error) string {
	var product *messages.ProductError
	if errors.As(err, &product) {
		return product.Code()
	}
	return messages.ErrorAppSpecUnresolved
}

// nodeState follows a node going offline or coming back: its instances read
// node_offline while it is away, pending once it is back (one indexed write
// each way).
func (s *Service) nodeState(nodeUUID string, online bool) error {
	node, err := s.store.AppNodeByUUID(nodeUUID)
	if errors.Is(err, approw.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if online {
		_, err = s.store.SetNodeAppsState(node.ID, []string{approw.StateNodeOffline}, false, approw.StatePending)
		return err
	}
	_, err = s.store.SetNodeAppsState(node.ID, []string{approw.StateNodeOffline, approw.StateJobsOnly}, true, approw.StateNodeOffline)
	return err
}
