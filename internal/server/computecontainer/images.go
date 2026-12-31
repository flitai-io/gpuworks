package computecontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Images saved from compute containers. They are rows of the platform's image
// catalog, which their owners do not manage; here an owner has their own.

// imageRemoveTimeout bounds the removal of a saved image's files by a node.
const imageRemoveTimeout = time.Minute

// Images are the saved images c may see; mine narrows an administrator's
// answer to the caller's own.
func (s *Service) Images(c Caller, mine bool) ([]dto.ComputeContainerSavedImage, error) {
	list, err := s.imagesOf(c, mine)
	if err != nil {
		return nil, err
	}
	var n names
	var users, nodes []uint
	var refs []string
	for _, i := range list {
		users, nodes, refs = append(users, i.UserID), append(nodes, i.NodeIDs...), append(refs, i.Ref)
	}
	if err := s.readNames(&n, users, nodes, nil); err != nil {
		return nil, fmt.Errorf("name what the saved images refer to: %w", err)
	}
	used, err := s.Store.ImageReferenceCounts(refs)
	if err != nil {
		return nil, err
	}
	repository := s.Store.ComputeContainerPolicy().ImageRepository
	out := make([]dto.ComputeContainerSavedImage, 0, len(list))
	for _, i := range list {
		inUse, actions := used[i.Ref] > 0, []string{}
		if !inUse && !i.Deleting {
			actions = append(actions, "delete")
		}
		if i.PushTarget(repository) != "" {
			actions = append(actions, "push")
		}
		var on ccrow.NodeName // the one it was saved on, for one that was copied too
		if len(i.NodeIDs) > 0 {
			on = n.nodes[i.NodeIDs[0]]
		}
		out = append(out, dto.ComputeContainerSavedImage{
			ID: i.ID, Name: i.Name, Image: i.Ref, OwnerID: i.UserID, Owner: n.users[i.UserID],
			ComputeContainerID: i.ComputeContainerID, NodeUUID: on.UUID, Node: on.Name,
			SizeBytes: i.SizeBytes, InUse: inUse, Deleting: i.Deleting,
			RegistryImage: i.RegistryRef, PushState: string(i.PushState), PushMessage: i.PushMessage, Actions: actions, CreatedAt: i.CreatedAt,
		})
	}
	return out, nil
}

func (s *Service) imagesOf(c Caller, mine bool) ([]ccrow.SavedImage, error) {
	switch {
	case c.PlatformAdmin && !mine:
		return s.Store.SavedImagesAcrossTenants()
	case c.administers(c.TenantID) && !mine:
		return s.InTenant(c.TenantID).SavedImages(0)
	}
	return s.InTenant(c.TenantID).SavedImages(c.UserID)
}

// DeleteImage deletes a saved image nothing uses. Its files go as soon as the
// node that holds it is there to remove them.
func (s *Service) DeleteImage(c Caller, id uint) error {
	image, err := s.imageOf(c, id)
	if err != nil {
		return err
	}
	return imageRefusal(image, c.Writes(image.TenantID).DeleteSavedImage(id))
}

// imageOf is saved image id, for someone who may see it.
func (s *Service) imageOf(c Caller, id uint) (ccrow.SavedImage, error) {
	list, err := s.imagesOf(c, false)
	if err != nil {
		return ccrow.SavedImage{}, err
	}
	at := slices.IndexFunc(list, func(i ccrow.SavedImage) bool { return i.ID == id })
	if at < 0 {
		return ccrow.SavedImage{}, notFound("image")
	}
	return list[at], nil
}

// removeImages has the nodes remove the files of the images being deleted.
func (s *Service) removeImages(ctx context.Context) error {
	images, err := s.Store.DeletingSavedImagesAcrossTenants()
	if err != nil || len(images) == 0 {
		return err
	}
	var ids []uint
	for _, i := range images {
		ids = append(ids, i.NodeIDs...)
	}
	nodes, err := s.Store.ComputeContainerNodeNames(ids)
	if err != nil {
		return err
	}
	// One item an image: its nodes are asked one after another.
	due := map[string][]ccrow.SavedImage{}
	for _, i := range images {
		due[i.Ref] = []ccrow.SavedImage{i}
	}
	eachNode(ctx, due, func(_ string, i ccrow.SavedImage) {
		s.warn(ctx, "remove a deleted saved image", s.removeImage(ctx, nodes, i), "image", i.Ref)
	})
	return nil
}

// removeImage has the nodes that hold image remove its files, then forgets it.
// While one of them is away it stays to be removed.
func (s *Service) removeImage(ctx context.Context, nodes map[uint]ccrow.NodeName, image ccrow.SavedImage) error {
	for _, id := range image.NodeIDs {
		uuid := nodes[id].UUID
		if uuid == "" {
			continue // the node was deleted
		}
		if !s.Nodes.HasCap(uuid, proto.CapComputeContainers) {
			return nil
		}
		if err := s.removeImageFiles(ctx, uuid, image.Ref); err != nil {
			return err
		}
	}
	return s.InTenant(image.TenantID).RemoveSavedImage(image.ID)
}

// removeImageFiles removes image ref from node. A runtime refuses to remove
// what it does not have, so it is asked first.
func (s *Service) removeImageFiles(ctx context.Context, node, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, imageRemoveTimeout)
	defer cancel()
	raw, err := s.Nodes.CallNode(ctx, node, proto.RPCImageExists, proto.ImageExistsParams{ImageRef: ref})
	if err != nil {
		return err
	}
	var there struct {
		Exists bool `json:"exists"`
	}
	if err := json.Unmarshal(raw, &there); err != nil {
		return fmt.Errorf("read the node's answer: %w", err)
	}
	if !there.Exists {
		return nil
	}
	_, err = s.Nodes.CallNode(ctx, node, proto.RPCImageRemove, proto.ImageRemoveParams{ImageRef: ref})
	return err
}
