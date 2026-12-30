package computecontainer

import (
	"errors"
	"fmt"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// NoCardsError refuses a start whose cards are taken, with what the caller
// can do instead.
type NoCardsError struct {
	*messages.ProductError
	Options []dto.ComputeContainerStartOption
}

func (e *NoCardsError) Unwrap() error { return e.ProductError }

func notFound(kind string) error {
	return messages.WrapProductError(messages.ErrorComputeContainerNotFound, "no such "+strings.ReplaceAll(kind, "_", " "), map[string]any{"kind": kind}, ccrow.ErrNotFound)
}

func stateConflict(cc ccrow.ComputeContainer) error {
	return messages.WrapProductError(messages.ErrorComputeContainerState, "the container is "+cc.State+", which does not allow this",
		map[string]any{"state": cc.State}, ccrow.ErrState)
}

// refusal turns what the store answered about cc into the caller's error;
// anything else passes through as the server's own failure.
func refusal(cc ccrow.ComputeContainer, err error) error {
	var quota *ccrow.QuotaError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &quota):
		return messages.WrapProductError(messages.ErrorComputeContainerQuota,
			fmt.Sprintf("the quota of %s is %d; %d in use, %d more asked for", quota.Kind, quota.Limit, quota.Used, quota.Want),
			map[string]any{"kind": quota.Kind, "used": quota.Used, "want": quota.Want, "limit": quota.Limit}, err)
	case errors.Is(err, ccrow.ErrNotFound):
		return notFound("compute_container")
	case errors.Is(err, ccrow.ErrVolumeMissing):
		return notFound("volume")
	case errors.Is(err, sshkeys.ErrMissing):
		return notFound("key")
	case errors.Is(err, ccrow.ErrImageMissing):
		return notFound("image")
	case errors.Is(err, ccrow.ErrNameTaken):
		return messages.WrapProductError(messages.ErrorComputeContainerNameTaken, "you already have one named "+cc.Name, map[string]any{"name": cc.Name}, err)
	case errors.Is(err, ccrow.ErrTooManyPorts):
		return invalid("ports", ReasonTooMany)
	case errors.Is(err, ccrow.ErrVolumeInUse):
		return messages.WrapProductError(messages.ErrorComputeContainerVolumeInUse, "another container uses the data volume", nil, err)
	case errors.Is(err, ccrow.ErrQueueFull):
		return messages.WrapProductError(messages.ErrorComputeContainerQueueFull, "too many starts wait for GPUs already", nil, err)
	case errors.Is(err, ccrow.ErrState):
		return stateConflict(cc)
	}
	return err
}

// imageRefusal is refusal for a request about saved image i itself.
func imageRefusal(i ccrow.SavedImage, err error) error {
	switch {
	case errors.Is(err, ccrow.ErrNotFound):
		return notFound("image")
	case errors.Is(err, ccrow.ErrState):
		return messages.WrapProductError(messages.ErrorComputeContainerImagePushState, "the image is being pushed or deleted, was pushed already, or is on no node", nil, err)
	}
	return refusal(ccrow.ComputeContainer{Name: i.Name}, err)
}

// volumeRefusal is refusal for a request about volume v itself.
func volumeRefusal(v ccrow.Volume, err error) error {
	switch {
	case errors.Is(err, ccrow.ErrNotFound):
		return notFound("volume")
	case errors.Is(err, ccrow.ErrVolumeShrinks):
		return invalid("limit_bytes", ReasonShrinks)
	case errors.Is(err, ccrow.ErrState):
		return messages.WrapProductError(messages.ErrorComputeContainerState, "the data volume is "+string(v.State)+", which does not allow this",
			map[string]any{"state": string(v.State)}, err)
	}
	return refusal(ccrow.ComputeContainer{Name: v.Name}, err)
}
