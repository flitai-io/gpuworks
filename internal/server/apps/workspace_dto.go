package apps

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Actions on a workspace (dto.AppWorkspace.Actions).
const (
	WorkspaceActionStop     = "stop"
	WorkspaceActionStart    = "start"
	WorkspaceActionRestart  = "restart"
	WorkspaceActionDelete   = "delete"
	WorkspaceActionRecreate = "recreate"
	WorkspaceActionSnapshot = "snapshot"
	WorkspaceActionOpenPort = "open_port"
	WorkspaceActionTerminal = "terminal"
)

// workspaceDTO is a workspace on the wire.
func (s *Service) workspaceDTO(ws approw.Workspace, n *names) dto.AppWorkspace {
	node := n.node(ws.NodeID)
	online := node.UUID != "" && s.nodes.Online(node.UUID)
	out := dto.AppWorkspace{
		ID: ws.ID, InstanceID: ws.InstanceID, App: ws.App, Name: ws.Name, Description: ws.Description,
		State: ws.State, Desired: ws.Desired,
		Node:  dto.AppWorkspaceNode{UUID: node.UUID, Name: node.Name, Online: online},
		Image: ws.Image, Command: nonNil(ws.Command), Args: nonNil(ws.Args), Env: map[string]string{}, Labels: map[string]string{},
		Mounts: mountsDTO(ws.Mounts), Ports: []dto.AppWorkspacePort{}, GPUIndexes: []int{}, LastGPUIndexes: nonNilInts(ws.LastCards),
		GPUs:     dto.AppWorkspaceGPUs{Indexes: ws.Cards.Indexes, Rule: ws.Cards.Rule, Count: ws.Cards.RuleCount},
		ShmBytes: ws.ShmBytes, User: ws.User, WorkingDir: ws.WorkingDir, SSHUser: sshUserOf(ws), MaxLifetimeSeconds: ws.MaxLifetimeSeconds,
		CreatedVia: ws.CreatedVia, CreatedAt: ws.CreatedAt, UpdatedAt: ws.UpdatedAt, StartedAt: ws.StartedAt, StoppedAt: ws.StoppedAt,
		Activity: dto.AppWorkspaceActivity{LastTerminalAt: ws.LastTerminalAt, LastTunnelAt: ws.LastTunnelAt, LastHTTPAt: ws.LastHTTPAt},
		Connect:  dto.AppWorkspaceConnect{ForwardCommands: []dto.AppWorkspaceForwardCommand{}},
	}
	if inst, ok := n.instance(ws.InstanceID); ok {
		out.InstanceName = inst.Name
	}
	for _, e := range ws.Env {
		out.Env[e.Name] = e.Value
	}
	for _, l := range ws.Labels {
		out.Labels[l.Key] = l.Value
	}
	for _, p := range ws.Ports {
		out.Ports = append(out.Ports, dto.AppWorkspacePort{Name: p.Name, Port: p.Port, Protocol: p.Protocol, HostPort: p.HostPort, EntryPort: p.EntryPort})
	}
	for _, c := range ws.Held {
		out.GPUIndexes = append(out.GPUIndexes, c.Index)
	}
	sort.Ints(out.GPUIndexes)
	if ws.Code != "" {
		out.Failure = workspaceFailure(ws.Code, ws.Message)
		switch {
		case ws.Code == proto.ErrorWorkspaceLifetime:
			out.Failure.Params["seconds"] = strconv.Itoa(ws.MaxLifetimeSeconds)
		case ws.Code == proto.ErrorWorkspaceWaitTimeout && ws.WaitSince != nil && ws.WaitDeadline != nil:
			out.Failure.Params["seconds"] = strconv.Itoa(int(ws.WaitDeadline.Sub(*ws.WaitSince).Round(time.Second).Seconds()))
		}
	}
	if ws.CreatedBy != 0 {
		out.CreatedBy = &dto.AppWorkspaceUser{ID: ws.CreatedBy, Username: n.username(ws.CreatedBy)}
	}
	if ws.MaxLifetimeSeconds > 0 && ws.StartedAt != nil && ws.Desired == proto.WorkspaceDesiredRunning {
		at := ws.StartedAt.Add(time.Duration(ws.MaxLifetimeSeconds) * time.Second)
		out.StopsAt = &at
	}
	if ws.State == proto.WorkspaceWaiting && ws.WaitDeadline != nil {
		w := &dto.AppWorkspaceWait{Deadline: *ws.WaitDeadline}
		if ws.WaitSince != nil {
			w.Since = *ws.WaitSince
		}
		w.Reason = s.workspaceWaitReason(ws, node)
		out.Wait = w
	}
	if ws.Snapshot.Seq > 0 {
		sn := ws.Snapshot
		out.Snapshot = &dto.AppWorkspaceSnapshot{Seq: sn.Seq, Name: sn.Name, Description: sn.Description, Ref: sn.Ref,
			Exclude: nonNil(sn.Exclude), State: sn.State, MaxBytes: sn.MaxBytes, SizeBytes: sn.SizeBytes, ImageID: sn.ImageID,
			StartedAt: sn.StartedAt, FinishedAt: sn.FinishedAt}
		if sn.Code != "" {
			out.Snapshot.Failure = workspaceFailure(sn.Code, sn.Message)
			if sn.Code == proto.ErrorWorkspaceSnapshotTooLarge {
				out.Snapshot.Failure.Params["size_bytes"] = strconv.FormatInt(sn.SizeBytes, 10)
				out.Snapshot.Failure.Params["max_bytes"] = strconv.FormatInt(sn.MaxBytes, 10)
			}
		}
	}
	out.Connect = workspaceConnect(ws, node.ServerURL)
	out.Actions = workspaceActions(ws, online)
	return out
}

// workspaceFailure is a failure (or a stop reason) on the wire.
func workspaceFailure(code, message string) *dto.AppJobRunFailure {
	return &dto.AppJobRunFailure{Code: code, Params: map[string]string{}, Message: message}
}

// workspaceWaitReason is why a waiting workspace cannot claim its cards
// now, read now (nil when its turn comes with the next pass).
func (s *Service) workspaceWaitReason(ws approw.Workspace, node approw.Node) *dto.AppJobRunFailure {
	wst, err := s.workspaceStore()
	if err != nil || ws.WaitSince == nil {
		return nil
	}
	blocker := wst.AppWorkspaceWaitBlocker(approw.WorkspaceStart{ID: ws.ID, Cards: ws.Cards}, *ws.WaitSince)
	if blocker == nil {
		return nil
	}
	return failureOf(s.workspaceError(blocker, errCtx{node: node, ws: ws}))
}

// workspaceActions are what may be done with a workspace now.
func workspaceActions(ws approw.Workspace, online bool) []string {
	out := []string{}
	if ws.Desired == proto.WorkspaceDesiredDeleted {
		return out
	}
	if workspaceLost(ws) {
		// Its node was deleted under it: nothing is left but the record.
		return append(out, WorkspaceActionDelete)
	}
	running := ws.Desired == proto.WorkspaceDesiredRunning && ws.State == proto.WorkspaceRunning
	stoppable := ws.Desired == proto.WorkspaceDesiredRunning && ws.State != proto.WorkspaceFailed
	// What the user asked last decides: a start or a recreate of a
	// workspace asked to stop is taken while its node is still stopping it.
	snapshotting := ws.Snapshot.State == approw.SnapshotRunning
	recreatable := !snapshotting && ws.State != proto.WorkspaceWaiting &&
		(ws.Desired == proto.WorkspaceDesiredStopped || ws.State == proto.WorkspaceFailed)
	startable := recreatable && !(ws.State == proto.WorkspaceFailed && ws.Code == proto.ErrorWorkspaceContainerLost)
	if stoppable {
		out = append(out, WorkspaceActionStop)
	}
	if startable {
		out = append(out, WorkspaceActionStart)
	}
	if running {
		out = append(out, WorkspaceActionRestart)
	}
	out = append(out, WorkspaceActionDelete)
	if recreatable {
		out = append(out, WorkspaceActionRecreate)
	}
	if online && ws.Created && ws.Snapshot.State != approw.SnapshotRunning &&
		(ws.State == proto.WorkspaceRunning || ws.State == proto.WorkspaceStopped) {
		out = append(out, WorkspaceActionSnapshot)
	}
	if running && online {
		for _, p := range ws.Ports {
			if p.Protocol == approw.PortHTTP {
				out = append(out, WorkspaceActionOpenPort)
				break
			}
		}
		out = append(out, WorkspaceActionTerminal)
	}
	return out
}

// serverPlaceholder stands for the server's address in a command when the
// node recorded none.
const serverPlaceholder = "$GPUWORKS_SERVER"

// workspaceConnect is the command lines that reach a workspace's tcp
// ports through the platform's tunnel: ssh for the port named ssh (or the
// only tcp port), a forward for each. server is the server's address as the
// workspace's node knows it. The token is never on the command line (where
// the shell history and the process list would keep it): the CLI reads it
// from $GPUWORKS_TOKEN, an administrator's read-write platform API token.
func workspaceConnect(ws approw.Workspace, server string) dto.AppWorkspaceConnect {
	out := dto.AppWorkspaceConnect{ForwardCommands: []dto.AppWorkspaceForwardCommand{}}
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		server = serverPlaceholder
	}
	var tcp []approw.WorkspacePort
	for _, p := range ws.Ports {
		if p.Protocol == approw.PortTCP {
			tcp = append(tcp, p)
		}
	}
	base := "gpuworks workspace %s --server " + server + " " + ws.ID + " %s"
	for _, p := range tcp {
		local := p.Port
		if local < 1024 {
			local = p.HostPort
		}
		out.ForwardCommands = append(out.ForwardCommands, dto.AppWorkspaceForwardCommand{
			Port: p.Name, Command: sprintf(base, "forward", p.Name) + " " + strconv.Itoa(local)})
	}
	var ssh *approw.WorkspacePort
	for i := range tcp {
		if tcp[i].Name == "ssh" {
			ssh = &tcp[i]
		}
	}
	if ssh == nil && len(tcp) == 1 {
		ssh = &tcp[0]
	}
	if ssh != nil {
		out.SSHCommand = "ssh -o ProxyCommand='" + sprintf(base, "proxy", ssh.Name) + "' " + sshUserOf(ws) + "@" + ws.ID
	}
	return out
}

// sshUserOf is the user a workspace's ssh command logs in as: the one it
// was created with, root when it names none.
func sshUserOf(ws approw.Workspace) string {
	if ws.SSHUser == "" {
		return DefaultWorkspaceSSHUser
	}
	return ws.SSHUser
}

func sprintf(format, a, b string) string {
	return strings.Replace(strings.Replace(format, "%s", a, 1), "%s", b, 1)
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func nonNilInts(list []int) []int {
	if list == nil {
		return []int{}
	}
	return list
}

// WorkspaceStats is what an idle policy reads of a workspace: the latest
// telemetry of each card it holds, its container's CPU and memory when its
// node reports them, and its last activity.
func (s *Service) WorkspaceStats(ctx context.Context, scope, id string) (dto.AppWorkspaceStats, error) {
	_, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspaceStats{}, err
	}
	out := dto.AppWorkspaceStats{ID: ws.ID, State: ws.State, GPUs: []dto.AppWorkspaceGPUStat{},
		Activity: dto.AppWorkspaceActivity{LastTerminalAt: ws.LastTerminalAt, LastTunnelAt: ws.LastTunnelAt, LastHTTPAt: ws.LastHTTPAt}}
	node, _ := s.store.AppNodeByID(ws.NodeID)
	if node.CPUCores > 0 {
		cores := node.CPUCores
		out.CPUCores = &cores
	}
	memory := map[int]int64{}
	if js, err := s.jobStore(); err == nil {
		if cards, err := js.AppJobNodeCards(ws.NodeID); err == nil {
			for _, c := range cards {
				memory[c.Index] = c.MemoryBytes
			}
		}
	}
	for _, c := range ws.Held {
		st := dto.AppWorkspaceGPUStat{Index: c.Index, MemoryTotalBytes: memory[c.Index]}
		if s.gpuSamples != nil && node.UUID != "" {
			sample := s.gpuSamples(node.UUID, c.Index)
			st.UtilizationPercent, st.MemoryUsedBytes, st.SampledAt = sample.UtilizationPercent, sample.MemoryUsedBytes, sample.At
		}
		out.GPUs = append(out.GPUs, st)
	}
	sort.Slice(out.GPUs, func(i, j int) bool { return out.GPUs[i].Index < out.GPUs[j].Index })
	if src, ok := s.nodes.(interface {
		WorkspaceSample(id string) (approw.WorkspaceSample, bool)
	}); ok {
		if sample, ok := src.WorkspaceSample(ws.ID); ok {
			at := sample.At
			out.CPUPercent, out.MemoryBytes, out.SampledAt = sample.CPUPercent, sample.MemoryBytes, &at
		}
	}
	return out, nil
}

// touchEvery is how often one kind of use of a workspace is written.
const touchEvery = time.Minute

// touchesMax bounds the uses remembered; past it the map starts over.
const touchesMax = 8192

// workspaceTouches remembers when each use of each workspace was last
// written, so a use is written at most once a minute. Keyed by workspace
// and kind; Forget drops a deleted workspace.
type workspaceTouches struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (t *workspaceTouches) due(id, kind string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := id + "\x00" + kind
	if at, ok := t.last[key]; ok && now.Sub(at) < touchEvery && !now.Before(at) {
		return false
	}
	if t.last == nil || len(t.last) >= touchesMax {
		t.last = map[string]time.Time{}
	}
	t.last[key] = now
	return true
}

// Forget drops what is remembered of workspace id.
func (t *workspaceTouches) Forget(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for key := range t.last {
		if strings.HasPrefix(key, id+"\x00") {
			delete(t.last, key)
		}
	}
}

// TouchWorkspace records a use of workspace id (kind ActivityTerminal,
// ActivityTunnel or ActivityHTTP), written at most once a minute.
func (s *Service) TouchWorkspace(id, kind string) {
	now := time.Now().UTC()
	if !s.touches.due(id, kind, now) {
		return
	}
	wst, err := s.workspaceStore()
	if err != nil {
		return
	}
	if err := wst.TouchAppWorkspace(id, kind, now); err != nil {
		s.log.Debug("record a workspace's use", "workspace", id, "err", err)
	}
}

// forgetWorkspace drops what is kept in memory of a deleted workspace.
func (s *Service) forgetWorkspace(id string) {
	s.touches.Forget(id)
	if f, ok := s.nodes.(interface{ ForgetWorkspace(id string) }); ok {
		f.ForgetWorkspace(id)
	}
}
