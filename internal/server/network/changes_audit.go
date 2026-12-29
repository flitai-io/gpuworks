package network

import (
	"context"
	"errors"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// CreateNetworkAudited validates and stores a new network, recording its audit
// event in the same transaction.
func (s *Service) CreateNetworkAudited(ctx context.Context, by store.Audit, spec NetworkSpec) (*store.Network, error) {
	n, err := s.validNetwork(spec)
	if err != nil {
		return nil, err
	}
	return s.store.CreateNetworkAudited(ctx, by, n)
}

// UpdateNetworkAudited validates and replaces a network's fields, recording
// its audit event in the same transaction.
func (s *Service) UpdateNetworkAudited(ctx context.Context, by store.Audit, id uint, spec NetworkSpec) (*store.Network, error) {
	n, err := s.validNetwork(spec)
	if err != nil {
		return nil, err
	}
	n.ID = id
	return s.store.UpdateNetworkAudited(ctx, by, n)
}

// DeleteNetworkAudited removes a network with its attachments and test runs,
// recording its audit event in the same transaction.
func (s *Service) DeleteNetworkAudited(ctx context.Context, by store.Audit, id uint) error {
	if !s.Dedicated() {
		return ErrDedicatedUnavailable
	}
	return s.store.DeleteNetworkAudited(ctx, by, id)
}

// AttachAudited attaches a network to a node or a label, recording its audit
// event in the same transaction.
func (s *Service) AttachAudited(ctx context.Context, by store.Audit, networkID uint, spec AttachmentSpec) (*store.NetworkAttachment, error) {
	if !s.Dedicated() {
		return nil, ErrDedicatedUnavailable
	}
	network, err := s.store.GetNetwork(networkID)
	if err != nil {
		return nil, err
	}
	att := &store.NetworkAttachment{NetworkID: network.ID}
	nodeUUID, labelKey := strings.TrimSpace(spec.NodeUUID), strings.TrimSpace(spec.LabelKey)
	switch {
	case nodeUUID != "" && labelKey == "":
		node, err := s.store.NodeByUUID(nodeUUID)
		if err != nil {
			return nil, &InvalidError{Kind: InvalidTarget, Value: nodeUUID, Detail: "attachment node not found"}
		}
		att.NodeID = node.ID
		if err := applyOverrides(network.Type, att, spec.Overrides); err != nil {
			return nil, err
		}
	case labelKey != "" && nodeUUID == "":
		o := spec.Overrides
		if strings.TrimSpace(o.Interface) != "" || strings.TrimSpace(o.IP) != "" || len(o.HCAs) > 0 {
			return nil, &InvalidError{Kind: InvalidOverride, Field: "target", Value: "label"}
		}
		value := strings.TrimSpace(spec.LabelValue)
		if err := validateAttachmentLabel(labelKey, value); err != nil {
			return nil, err
		}
		att.LabelKey, att.LabelValue = labelKey, value
	default:
		return nil, &InvalidError{Kind: InvalidTarget, Detail: "attach to exactly one of node_uuid or label_key"}
	}
	return s.store.CreateNetworkAttachmentAudited(ctx, by, att)
}

// AttachNodesAudited attaches a network to each listed node in one audited
// transaction.
func (s *Service) AttachNodesAudited(ctx context.Context, by store.Audit, networkID uint, uuids []string) ([]AttachResult, error) {
	if !s.Dedicated() {
		return nil, ErrDedicatedUnavailable
	}
	outcomes, err := s.store.AttachNetworkNodesAudited(ctx, by, networkID, uuids)
	if err != nil {
		return nil, err
	}
	out := make([]AttachResult, 0, len(outcomes))
	for _, o := range outcomes {
		switch o.Status {
		case "attached":
			out = append(out, AttachResult{NodeUUID: o.NodeUUID, Status: AttachAttached})
		case "already":
			out = append(out, AttachResult{NodeUUID: o.NodeUUID, Status: AttachAlready})
		default:
			out = append(out, AttachResult{
				NodeUUID: o.NodeUUID,
				Status:   AttachFailed,
				Err:      &InvalidError{Kind: InvalidTarget, Value: o.NodeUUID, Detail: "attachment node not found"},
			})
		}
	}
	return out, nil
}

// UpdateLabelAudited changes a label selector in place, recording its audit
// event in the same transaction.
func (s *Service) UpdateLabelAudited(ctx context.Context, by store.Audit, networkID, attachmentID uint, key, value string) error {
	if !s.Dedicated() {
		return ErrDedicatedUnavailable
	}
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	if err := validateAttachmentLabel(key, value); err != nil {
		return err
	}
	err := s.store.UpdateNetworkAttachmentLabelAudited(ctx, by, networkID, attachmentID, key, value)
	if errors.Is(err, store.ErrNotFound) {
		return ErrAttachmentNotFound
	}
	if errors.Is(err, store.ErrNetworkAttachmentNotLabel) {
		return &InvalidError{Kind: InvalidTarget, Detail: "select a label attachment to change its selector"}
	}
	return err
}

// UpdateOverridesAudited replaces a node attachment's overrides, recording its
// audit event in the same transaction.
func (s *Service) UpdateOverridesAudited(ctx context.Context, by store.Audit, networkID, attachmentID uint, o Overrides) (*store.NetworkAttachment, error) {
	if !s.Dedicated() {
		return nil, ErrDedicatedUnavailable
	}
	network, err := s.store.GetNetwork(networkID)
	if err != nil {
		return nil, err
	}
	attachments, err := s.store.ListNetworkAttachments()
	if err != nil {
		return nil, err
	}
	var current *store.NetworkAttachment
	for i := range attachments {
		if attachments[i].ID == attachmentID && attachments[i].NetworkID == network.ID {
			current = &attachments[i]
		}
	}
	if current == nil {
		return nil, ErrAttachmentNotFound
	}
	if current.NodeID == 0 {
		return nil, &InvalidError{Kind: InvalidOverride, Field: "target", Value: "label"}
	}
	if err := applyOverrides(network.Type, current, o); err != nil {
		return nil, err
	}
	return s.store.UpdateNetworkAttachmentOverridesAudited(ctx, by, network.ID, attachmentID, current.Interface, current.IP, store.DecodeStringList(current.HCAs))
}

// DetachAudited removes one attachment of a network, recording its audit event
// in the same transaction.
func (s *Service) DetachAudited(ctx context.Context, by store.Audit, networkID, attachmentID uint) error {
	if !s.Dedicated() {
		return ErrDedicatedUnavailable
	}
	if err := s.store.DeleteNetworkAttachmentAudited(ctx, by, networkID, attachmentID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrAttachmentNotFound
		}
		return err
	}
	return nil
}

// EditHCAsAudited applies one HCA edit, recording its audit event in the same
// transaction. A no-op edit marks the request unchanged.
func (s *Service) EditHCAsAudited(ctx context.Context, by store.Audit, networkID uint, edit HCAEdit) error {
	if !s.Dedicated() {
		return ErrDedicatedUnavailable
	}
	network, err := s.store.GetNetwork(networkID)
	if err != nil {
		return err
	}
	if !netplan.UsesRails(network.Type) {
		return ErrNotRDMA
	}
	st, err := s.State()
	if err != nil {
		return err
	}
	onNetwork := map[uint]netplan.Resolved{}
	for _, r := range st.Resolved {
		if r.Network.ID == networkID {
			onNetwork[r.NodeID] = r
		}
	}
	byUUID := map[string]store.Node{}
	byID := map[uint]store.Node{}
	for _, n := range st.Nodes {
		byUUID[n.UUID], byID[n.ID] = n, n
	}
	target := func() (store.Node, netplan.Resolved, error) {
		node, ok := byUUID[strings.TrimSpace(edit.NodeUUID)]
		if !ok {
			return store.Node{}, netplan.Resolved{}, ErrNodeNotOnNetwork
		}
		r, ok := onNetwork[node.ID]
		if !ok {
			return store.Node{}, netplan.Resolved{}, ErrNodeNotOnNetwork
		}
		return node, r, nil
	}
	pins := map[uint][]string{}
	switch edit.Op {
	case HCAAdd:
		node, r, err := target()
		if err != nil {
			return err
		}
		port, ok := portOf(node, network.Type, edit.HCA)
		if !ok {
			return ErrHCANotOnNode
		}
		if contains(r.HCAs, port) {
			by.Mark.NoteUnchanged()
			return nil
		}
		pins[node.ID] = append(append([]string(nil), r.HCAs...), port)
	case HCARemove:
		only := strings.TrimSpace(edit.NodeUUID)
		if only != "" {
			if _, _, err := target(); err != nil {
				return err
			}
		}
		for nodeID, r := range onNetwork {
			node := byID[nodeID]
			if only != "" && node.UUID != only {
				continue
			}
			port, ok := portOf(node, network.Type, edit.HCA)
			if !ok || !contains(r.HCAs, port) {
				port = strings.TrimSpace(edit.HCA)
				if !contains(r.HCAs, port) {
					continue
				}
			}
			var kept []string
			for _, hca := range r.HCAs {
				if hca != port {
					kept = append(kept, hca)
				}
			}
			if len(kept) == 0 {
				return &LastRailError{Node: node.DisplayName()}
			}
			pins[nodeID] = kept
		}
		if len(pins) == 0 {
			return ErrHCANotUsed
		}
	case HCAReset:
		node, _, err := target()
		if err != nil {
			return err
		}
		pins[node.ID] = nil
	default:
		return &InvalidError{Kind: InvalidOverride, Field: "op", Value: edit.Op}
	}
	return s.store.PinNetworkRailsAudited(ctx, by, networkID, pins)
}
