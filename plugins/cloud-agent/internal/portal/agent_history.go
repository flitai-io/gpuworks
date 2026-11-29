package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"strings"
)

// Agent history comes from OpenClaw's public Gateway RPC, independently of
// the portal's conversation projection. It verifies the persisted native
// session after pause/resume without exposing arbitrary Exec to the user.
func (s *Server) agentHistory(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, lease, done, ok := s.access(w, r, u)
	if !ok {
		return
	}
	defer done()
	if ws.AgentKind == "hermes" {
		s.hermesHistory(w, r, ws, lease)
		return
	}
	params, _ := json.Marshal(struct {
		SessionKey string `json:"sessionKey"`
	}{"agent:main:" + ws.ID})
	quoted := "'" + strings.ReplaceAll(string(params), "'", "'\"'\"'") + "'"
	result, e := s.Life.Runtime.Exec(r.Context(), scope(ws), lease.SandboxID, cubesandbox.ExecRequest{Command: fmt.Sprintf("openclaw gateway call chat.history --json --timeout %d --params %s", openclaw.GatewayRPCTimeoutMS, quoted), TimeoutSeconds: openclaw.GatewayCommandTimeoutSeconds})
	if e != nil {
		fail(w, 502, e)
		return
	}
	if result.ExitCode != 0 || !json.Valid([]byte(result.Stdout)) {
		fail(w, 502, errors.New("OpenClaw native history is unavailable; no portal history was substituted"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=agent-session.json")
	_, _ = w.Write([]byte(result.Stdout))
}
