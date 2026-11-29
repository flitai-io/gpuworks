package cubesandbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

func (c *Client) Persist(ctx context.Context, s Scope, id string) (PersistResult, error) {
	v, err := c.Observe(ctx, s, id)
	if err != nil {
		return PersistResult{}, err
	}
	if !v.Known {
		return PersistResult{}, errors.New("sandbox absent or ownership mismatch")
	}
	if v.TaskActive {
		return PersistResult{}, errors.New("sandbox has active operations")
	}
	if v.State == "paused" {
		return PersistResult{Confirmed: true, SandboxID: id, VolumeID: v.VolumeID, SavedAt: time.Now().UTC()}, nil
	}
	sb, err := c.connect(ctx, s, id)
	if err != nil {
		return PersistResult{}, err
	}
	if v.AgentKind == "hermes" {
		idle, err := sb.Commands().Run(ctx, "python3 -c "+shellQuote(hermesIdle), sdk.CommandOptions{Timeout: 10 * time.Second})
		if err != nil {
			return PersistResult{}, fmt.Errorf("Hermes native idle state unconfirmed: %w", err)
		}
		if idle.ExitCode != 0 {
			return PersistResult{}, errors.New("Hermes native work is active or idle status is unconfirmed")
		}
	}
	out, err := sb.Commands().Run(ctx, "sync", sdk.CommandOptions{Timeout: 10 * time.Second})
	if err != nil {
		return PersistResult{}, err
	}
	if out.ExitCode != 0 {
		return PersistResult{}, fmt.Errorf("sandbox sync failed: exit %d", out.ExitCode)
	}
	// Pause is Cube's atomic save-and-release operation. Wait for the public
	// API to confirm paused; a separate manual snapshot would survive every
	// resume and leak storage on each idle cycle.
	if err := sb.Pause(ctx, sdk.PauseOptions{Timeout: 60 * time.Second}); err != nil {
		return PersistResult{}, fmt.Errorf("pause persistence not confirmed: %w", err)
	}
	observed, err := c.find(ctx, s, id, "")
	if err != nil {
		return PersistResult{}, fmt.Errorf("read paused state: %w", err)
	}
	if !observed.Known || observed.State != "paused" {
		return PersistResult{}, errors.New("pause completed without independently observed paused state")
	}
	return PersistResult{Confirmed: true, SandboxID: id, VolumeID: v.VolumeID, SavedAt: time.Now().UTC()}, nil
}
func (c *Client) Stop(ctx context.Context, s Scope, id string, p PersistResult) error {
	if !p.Confirmed || p.SandboxID != id || p.SavedAt.IsZero() {
		return errors.New("confirmed sandbox persistence is required before stop")
	}
	v, err := c.Observe(ctx, s, id)
	if err != nil {
		return err
	}
	if !v.Known {
		return errors.New("sandbox absent or ownership mismatch")
	}
	if v.TaskActive {
		return errors.New("sandbox has active operations")
	}
	if v.State == "paused" {
		return nil
	}
	sb, err := c.connect(ctx, s, id)
	if err != nil {
		return err
	}
	return sb.Pause(ctx, sdk.PauseOptions{Timeout: 60 * time.Second})
}
func (c *Client) Delete(ctx context.Context, s Scope, id string) error {
	v, err := c.Observe(ctx, s, id)
	if err != nil {
		return err
	}
	if !v.Known {
		return nil
	}
	if v.TaskActive {
		return errors.New("sandbox has active operations")
	}
	// Connecting would wake a paused sandbox. A public SDK-attached handle can
	// issue Kill only after the ownership read above, without a connect RPC.
	// SDK Connect always resumes, so use the public CubeAPI delete directly.
	return c.deletePublic(ctx, id)
}
