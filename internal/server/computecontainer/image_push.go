package computecontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// A saved image is on the node that saved it. Pushed to the registry the
// administrator names, every node can start from it, with the logins the site
// has for pulls.

// imagePushTimeout is how long a node may take to say how a push goes.
const imagePushTimeout = 30 * time.Second

// PushImage asks for a saved image to be pushed to the site's registry.
func (s *Service) PushImage(c Caller, id uint) error {
	image, err := s.imageOf(c, id)
	if err != nil {
		return err
	}
	repository := s.Store.ComputeContainerPolicy().ImageRepository
	if repository == "" {
		return messages.NewProductError(messages.ErrorComputeContainerImageRepositoryOff, "the site has no registry for saved images", nil)
	}
	return imageRefusal(image, c.Writes(image.TenantID).PushSavedImage(id, repository))
}

// pushImages has nodes push the images that are to be pushed.
func (s *Service) pushImages(ctx context.Context) error {
	images, err := s.Store.PushingSavedImagesAcrossTenants()
	if err != nil || len(images) == 0 {
		return err
	}
	var ids []uint
	for _, i := range images {
		ids = append(ids, i.NodeIDs...)
	}
	names, err := s.Store.ComputeContainerNodeNames(ids)
	if err != nil {
		return err
	}
	byNode := map[string][]ccrow.SavedImage{}
	for _, i := range images {
		at := slices.IndexFunc(i.NodeIDs, func(id uint) bool { return s.Nodes.HasCap(names[id].UUID, proto.CapComputeContainers) })
		if at >= 0 { // else it waits until one is back
			node := names[i.NodeIDs[at]].UUID
			byNode[node] = append(byNode[node], i)
		}
	}
	eachNode(ctx, byNode, func(node string, i ccrow.SavedImage) {
		s.warn(ctx, "push a saved image", s.pushImage(ctx, node, i), "image", i.Ref)
	})
	return nil
}

// pushImage starts the push of image on node, or asks how it goes, and notes
// its end.
func (s *Service) pushImage(ctx context.Context, node string, image ccrow.SavedImage) error {
	ctx, cancel := context.WithTimeout(ctx, imagePushTimeout)
	defer cancel()
	raw, err := s.Nodes.CallNode(ctx, node, proto.RPCComputeContainerImagePush, proto.ComputeContainerImagePushParams{Ref: image.Ref, Target: image.RegistryRef})
	if err != nil {
		return err
	}
	var status proto.ComputeContainerImagePushStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		return fmt.Errorf("read the node's answer: %w", err)
	}
	var end ccrow.ImagePushState
	switch status.State {
	case proto.ComputeContainerImagePushDone:
		end = ccrow.ImagePushed
	case proto.ComputeContainerImagePushFailed:
		end = ccrow.ImagePushFailed
	default:
		return nil
	}
	return s.InTenant(image.TenantID).EndSavedImagePush(image.ID, image.RegistryRef, end, shortened(status.Message))
}

// imageSource is what a node pulls to have cc's image: the registry's copy of a
// saved one, "" while there is none.
func (s *Service) imageSource(cc ccrow.ComputeContainer) (string, error) {
	if !proto.IsComputeContainerImage(cc.Image) {
		return cc.Image, nil
	}
	return s.InTenant(cc.TenantID).SavedImageInRegistry(cc.Image)
}

// pullPlan is where cc's node pulls its image from, nothing for a saved image
// that is on its nodes alone.
func (s *Service) pullPlan(cc ccrow.ComputeContainer) ([]proto.ImagePullCandidate, error) {
	source, err := s.imageSource(cc)
	if err != nil || source == "" {
		return nil, err
	}
	return s.Nodes.ImagePullPlan(cc.NodeID, source, copiesOf(source))
}
