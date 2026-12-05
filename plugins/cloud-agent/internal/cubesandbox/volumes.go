package cubesandbox

import (
	"context"
	"errors"
	"fmt"
	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

// A volume name is an HMAC of the owner/workspace identity and requested volume
// key. Cube volumes have no metadata ownership field; unguessable deterministic
// names prevent adopting another account's named volume during recovery.
func (c *Client) ensureVolume(ctx context.Context, name string) error {
	volume, err := c.sdk.GetVolume(ctx, name)
	if err == nil {
		if volume.VolumeID != name {
			return errors.New("Cube volume identity mismatch")
		}
		return nil
	}
	if !errors.Is(err, sdk.ErrVolumeNotFound) {
		return err
	}
	volume, err = c.sdk.CreateVolume(ctx, sdk.CreateVolumeOptions{Name: name})
	if err != nil {
		var api *sdk.APIError
		if errors.As(err, &api) && api.StatusCode == 409 {
			v, getErr := c.sdk.GetVolume(ctx, name)
			if getErr == nil && v.VolumeID == name {
				return nil
			}
			return fmt.Errorf("volume conflict requires reconciliation: %w", err)
		}
		return fmt.Errorf("named volume %s creation not confirmed; reconcile this same name: %w", name, err)
	}
	if volume.VolumeID != name {
		return errors.New("Cube created volume with unexpected identity; preserve resource")
	}
	return nil
}
