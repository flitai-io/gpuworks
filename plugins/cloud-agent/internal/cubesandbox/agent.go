package cubesandbox

import (
	"context"
	"errors"
	"strings"
)

// Workspace roots come only from ownership-checked immutable sandbox metadata.
// Legacy sandboxes without agent_kind retain their OpenClaw volume layout.
func (c *Client) workspaceScript(ctx context.Context, scope Scope, id, script string) (string, error) {
	v, err := c.find(ctx, scope, id, "")
	if err != nil {
		return "", err
	}
	if !v.Known {
		return "", errors.New("sandbox absent")
	}
	switch v.AgentKind {
	case "openclaw", "":
		return script, nil
	case "hermes":
		return strings.ReplaceAll(script, "['root','.openclaw','workspace']", "['root','.hermes','workspace']"), nil
	default:
		return "", errors.New("unsupported sandbox agent kind")
	}
}
