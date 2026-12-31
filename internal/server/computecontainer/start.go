package computecontainer

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Create checks a request, stores the compute container and starts it.
func (s *Service) Create(ctx context.Context, c Caller, req dto.ComputeContainerCreateRequest) (ccrow.ComputeContainer, error) {
	if req.Privileged {
		if err := s.mayPrivilege(c); err != nil {
			return ccrow.ComputeContainer{}, err
		}
	}
	cc, asked, err := s.requested(ctx, c, req)
	if err != nil {
		return cc, err
	}
	if cc.WebPasswordHash, err = passwordHash("web_password", req.WebPassword); err != nil {
		return cc, err
	}
	policy := s.Store.ComputeContainerPolicy()
	if err := publicAllowed(policy, cc.Ports...); err != nil {
		return cc, err
	}
	volume, created, err := s.requestedVolume(c, req, policy)
	if err != nil {
		return cc, err
	}
	if created == nil && volume != nil {
		cc.VolumeID = volume.ID
	}
	p, err := s.plan(ctx, policy, cc, volume, asked, origin{})
	if err != nil {
		return cc, err
	}
	claim, err := p.claim(s, c, req.Wait)
	if err != nil {
		return cc, err
	}
	out, err := c.Writes(c.TenantID).CreateComputeContainer(cc, created, claim)
	return out, s.startRefusal(cc, p, err)
}

// Start starts a stopped compute container, with other cards when req asks for them.
func (s *Service) Start(ctx context.Context, c Caller, id string, req dto.ComputeContainerStartRequest) (ccrow.ComputeContainer, error) {
	cc, err := s.Allow(c, id, ActionStart)
	if err == nil {
		err = s.hostOpen(cc.Privileged)
	}
	if err != nil {
		return cc, err
	}
	if cc.MovesFrom != "" {
		out, err := c.Writes(cc.TenantID).RetryComputeContainerMove(id, s.Store.ComputeContainerPolicy().MaxSavedImages)
		return out, refusal(cc, err)
	}
	asked, err := s.askedAnew(ctx, cc, req.GPU, req.Size)
	if err != nil {
		return cc, err
	}
	volume, err := s.volumeOf(cc)
	if err != nil {
		return cc, err
	}
	p, err := s.plan(ctx, s.Store.ComputeContainerPolicy(), cc, volume, asked, origin{})
	if err != nil {
		return cc, err
	}
	claim, err := p.claim(s, c, req.Wait)
	if err != nil {
		return cc, err
	}
	out, err := c.Writes(cc.TenantID).StartComputeContainer(id, claim)
	return out, s.startRefusal(cc, p, err)
}

// askedAnew is what cc asked for, with other cards or another size where a
// request names them.
func (s *Service) askedAnew(ctx context.Context, cc ccrow.ComputeContainer, gpu *dto.ComputeContainerGPURequest, size *dto.ComputeContainerSize) (ccrow.Want, error) {
	asked := cc.Want
	var err error
	if cc.Privileged && size != nil {
		return asked, invalid("size", ReasonConflict)
	}
	if gpu != nil {
		if asked, err = s.requestedCards(ctx, *gpu, cc.Privileged); err != nil {
			return asked, err
		}
		if asked.Count == cc.Want.Count && asked.Matches(cc.Want.Vendor, cc.Want.Model) {
			asked.Size = cc.Want.Size // for other cards, the site's size again
		}
	}
	if size != nil {
		asked.Size, err = requestedSize(size)
	}
	return asked, err
}

// requested is the compute container a create request describes, and its cards.
func (s *Service) requested(ctx context.Context, c Caller, req dto.ComputeContainerCreateRequest) (ccrow.ComputeContainer, ccrow.Want, error) {
	cc := ccrow.ComputeContainer{TenantID: c.TenantID, UserID: c.UserID, Name: strings.TrimSpace(req.Name), Template: strings.TrimSpace(req.Template), Privileged: req.Privileged}
	var asked ccrow.Want
	if err := checkName("name", cc.Name); err != nil {
		return cc, asked, err
	}
	var err error
	if cc.Image, err = s.requestedImage(c, req.Image); err != nil {
		return cc, asked, err
	}
	if cc.Entrypoint, err = arguments("entrypoint", req.Entrypoint); err != nil {
		return cc, asked, err
	}
	if cc.Command, err = arguments("command", req.Command); err != nil {
		return cc, asked, err
	}
	switch {
	case len(cc.Entrypoint)+len(cc.Command) > 0: // whoever names a program wants it run
		cc.RunProgram = true
	case req.RunProgram != nil:
		cc.RunProgram = *req.RunProgram
	default:
		cc.RunProgram = runsByDefault(cc.Image)
	}
	if cc.Env, err = environment(req.Env); err != nil {
		return cc, asked, err
	}
	if cc.Ports, err = ports(req.Ports); err != nil {
		return cc, asked, err
	}
	if cc.SSHUser, err = sshUser(req.SSHUser); err != nil {
		return cc, asked, err
	}
	cc.Keys = requestedKeys(req.SSHKeyIDs)
	if cc.Mounts, err = s.requestedMounts(req.Mounts); err != nil {
		return cc, asked, err
	}
	if asked, err = s.requestedCards(ctx, req.GPU, cc.Privileged); err != nil {
		return cc, asked, err
	}
	if cc.Privileged && req.Size != nil {
		return cc, asked, invalid("size", ReasonConflict)
	}
	asked.Size, err = requestedSize(req.Size)
	return cc, asked, err
}

// requestedImage is the image a create request names. One saved from a
// compute container holds its user's files: only that user and the administrators may
// start from it, and to anyone else there is none.
func (s *Service) requestedImage(c Caller, asked string) (string, error) {
	ref, err := image(asked)
	if err != nil || !proto.IsComputeContainerImage(ref) {
		return ref, err
	}
	saved, err := s.InTenant(c.TenantID).SavedImages(0)
	if err != nil {
		return "", err
	}
	for _, i := range saved {
		if i.Ref == ref && !i.Deleting && (i.UserID == c.UserID || c.administers(c.TenantID)) {
			return ref, nil
		}
	}
	return "", notFound("image")
}

// requestedCards are the cards g asks for; for a whole machine it names the
// machine or the kind of its cards, or neither.
func (s *Service) requestedCards(ctx context.Context, g dto.ComputeContainerGPURequest, machine bool) (ccrow.Want, error) {
	read := want
	if machine {
		read = wantMachine
	}
	out, err := read(g)
	if err != nil || g.NodeUUID == "" {
		return out, err
	}
	nodes, err := s.fleet.read(ctx)
	if err != nil {
		return out, err
	}
	for _, n := range nodes {
		if n.UUID == g.NodeUUID {
			out.NodeID = n.ID
			return out, nil
		}
	}
	return out, notFound("node")
}

// requestedMounts gives each mount its place in the container, fixed from
// then on: renaming a model does not move the user's paths.
func (s *Service) requestedMounts(list []dto.ComputeContainerMountRequest) ([]ccrow.Mount, error) {
	out, err := mounts(list)
	if err != nil || len(out) == 0 {
		return out, err
	}
	var modelIDs []uint
	for _, m := range out {
		if m.Kind == ccrow.MountModel {
			modelIDs = append(modelIDs, m.RefID)
		}
	}
	models, err := s.Store.ModelNames(modelIDs)
	if err != nil {
		return nil, err
	}
	shared, err := s.sharedDirs()
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for i, m := range out {
		root, name := modelsTarget, models[m.RefID]
		if m.Kind == ccrow.MountShared {
			root, name = sharedTarget, shared[m.RefID].Name
		}
		if name == "" {
			return nil, notFound(m.Kind)
		}
		out[i].Target = path.Join(root, pathName(name))
		if taken[out[i].Target] {
			return nil, invalid("mounts", ReasonDuplicate)
		}
		taken[out[i].Target] = true
	}
	return out, nil
}

// pathName is name as one component of a path: "org/model" keeps its last part.
func pathName(name string) string {
	name = path.Base(path.Clean("/" + name))
	return strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`:,\`, r) {
			return '-' // separators of a runtime's mount options
		}
		return r
	}, name)
}

// requestedVolume is the data volume a create request names, and the one to
// make when it asks for a new one (then both are set).
func (s *Service) requestedVolume(c Caller, req dto.ComputeContainerCreateRequest, p ccrow.Policy) (volume, created *ccrow.Volume, err error) {
	v := req.Volume
	if v == nil {
		return nil, nil, nil
	}
	if v.ID != "" {
		row, err := s.FindVolume(c, v.ID)
		if err != nil {
			return nil, nil, err
		}
		if row.UserID != c.UserID {
			return nil, nil, notFound("volume")
		}
		return &row, nil, nil
	}
	row, err := s.newVolume(c, *v, req.Name, p)
	if err != nil {
		return nil, nil, err
	}
	return &row, &row, nil
}

func publicAllowed(p ccrow.Policy, list ...ccrow.Port) error {
	if slices.ContainsFunc(list, func(port ccrow.Port) bool {
		return port.Protocol == ccrow.PortHTTP && p.Visibility(port) != port.Visibility
	}) {
		return messages.NewProductError(messages.ErrorComputeContainerPublicPortsOff, "this site allows no public ports", nil)
	}
	return nil
}

// plan is where a start may take its cards.
type plan struct {
	cc         ccrow.ComputeContainer
	policy     ccrow.Policy
	want       ccrow.Want
	nodes      []Node // those the container and its volume leave open
	candidates []ccrow.Candidate
	refused    map[uint]string
	free       bool // some candidate seems to have the cards now
}

// origin is where a move starts: the node, and how much of the data volume is
// copied to the other one. A start that is no move has none.
type origin struct {
	nodeID uint
	bytes  int64
}

// plan reads the fleet for cc and ranks the nodes its start can use. An error
// is the server's own; a start no node can take is a plan without candidates.
// from is the node a move gets away from.
func (s *Service) plan(ctx context.Context, policy ccrow.Policy, cc ccrow.ComputeContainer, volume *ccrow.Volume, asked ccrow.Want, from origin) (plan, error) {
	p := plan{cc: cc, policy: policy}
	nodes, err := s.fleet.read(ctx)
	if err != nil {
		return p, err
	}
	images, err := s.Store.NodesWithImage(cc.Image)
	if err != nil {
		return p, err
	}
	pullable, err := s.pullable(cc)
	if err != nil {
		return p, err
	}
	bound := boundNode(cc, volume)
	var able []Node
	away := map[uint]string{}
	for _, n := range nodes {
		if bound != 0 && n.ID != bound {
			continue
		}
		p.nodes = append(p.nodes, n)
		switch {
		case n.ID == from.nodeID:
			away[n.ID] = NodeSame
		case !pullable && !images[n.ID]:
			away[n.ID] = NodeImage // no registry has it
		default:
			able = append(able, n)
		}
	}
	shared, err := s.sharedDirs()
	if err != nil {
		return p, err
	}
	var volumeStorage uint
	files := Files{}
	if volume != nil {
		volumeStorage = volume.StorageID
		if files.Room, err = s.roomFor(volumeStorage, from.bytes); err != nil {
			return p, err
		}
	}
	reach, err := s.reachOf(volumeStorage, cc.Mounts, shared)
	if err != nil {
		return p, err
	}
	files.There = reach.on
	if asked.Machine, asked.Privileged = cc.Privileged, cc.Privileged; asked.Machine {
		left, err := s.cardsLeft(cc.TenantID, cc.UserID, policy)
		if err != nil {
			return p, err
		}
		asked = wholeMachine(policy, able, asked, files, left)
	}
	if p.want, err = canonical(asked, nodes); err != nil {
		return p, err
	}
	p.candidates, p.refused, p.free = Candidates(policy, able, p.want, files, images)
	maps.Copy(p.refused, away)
	return p, nil
}

// pullable reports whether a node without cc's image can get it: a saved one is
// where it was saved unless it was pushed to a registry.
func (s *Service) pullable(cc ccrow.ComputeContainer) (bool, error) {
	if cc.Created || !proto.IsComputeContainerImage(cc.Image) {
		return true, nil
	}
	source, err := s.imageSource(cc)
	return source != "", err
}

// boundNode is the one node cc can run on, 0 for any: its container and a
// local volume stay where they are.
func boundNode(cc ccrow.ComputeContainer, volume *ccrow.Volume) uint {
	if cc.Created {
		return cc.NodeID
	}
	if volume != nil {
		return volume.NodeID
	}
	return 0
}

// canonical spells a request's cards the way the nodes report them, and gives
// named cards their model, so that everybody who waits for one kind of card
// waits in one queue.
func canonical(w ccrow.Want, nodes []Node) (ccrow.Want, error) {
	if w.Count == 0 {
		return w, nil
	}
	var kind *ccrow.NodeCard
	for _, n := range nodes {
		if w.NodeID != 0 && n.ID != w.NodeID {
			continue
		}
		for i := range n.Cards {
			card := &n.Cards[i]
			if !w.Matches(card.Vendor, card.Model) || (len(w.Indexes) > 0 && !slices.Contains(w.Indexes, card.Index)) {
				continue
			}
			if kind == nil {
				kind = card
			} else if len(w.Indexes) > 0 && (kind.Vendor != card.Vendor || kind.Model != card.Model) {
				return w, invalid("gpu.gpu_indexes", ReasonConflict)
			}
		}
	}
	if kind != nil {
		w.Vendor, w.Model = kind.Vendor, kind.Model
	}
	return w, nil
}

// claim is what the store is asked for; wait queues it.
func (p plan) claim(s *Service, c Caller, wait bool) (ccrow.Claim, error) {
	owner := p.cc.UserID
	if owner == 0 {
		owner = c.UserID
	}
	quota, err := s.quota(p.cc.TenantID, owner, p.policy)
	if err != nil {
		return ccrow.Claim{}, err
	}
	if len(p.candidates) == 0 {
		return ccrow.Claim{}, p.noNode()
	}
	out := ccrow.Claim{Want: p.want, Candidates: p.candidates, Quota: quota}
	if wait {
		until := s.Now().UTC().Add(time.Duration(p.policy.WaitHours) * time.Hour)
		out.Wait = &until
	}
	return out, nil
}

// noNode says why no node will do: the reason of the node that came closest,
// the last one in the order they are checked.
func (p plan) noNode() error {
	reason := NodeClosed
	for _, why := range p.refused {
		if slices.Index(nodeReasons, why) > slices.Index(nodeReasons, reason) {
			reason = why
		}
	}
	return messages.NewProductError(messages.ErrorComputeContainerNoNode, "no node can run this container ("+reason+")", map[string]any{"reason": reason})
}

// startRefusal is refusal for a start: one whose cards are taken also says
// what the caller can do instead.
func (s *Service) startRefusal(cc ccrow.ComputeContainer, p plan, err error) error {
	var busy *ccrow.BusyError
	if !errors.As(err, &busy) {
		return refusal(cc, err)
	}
	code, text := messages.ErrorComputeContainerNoCards, "the GPUs asked for are in use"
	if busy.Memory {
		code, text = messages.ErrorComputeContainerNoMemory, "the nodes that could run this have too little free memory"
	}
	return &NoCardsError{
		ProductError: messages.WrapProductError(code, text,
			map[string]any{"count": p.want.Count, "model": p.want.Model, "ahead": busy.Ahead}, err),
		Options: p.options(busy.Ahead),
	}
}

// options are the other ways to start: wait, take fewer cards, take another
// model, or start without one to reach the files.
func (p plan) options(ahead int) []dto.ComputeContainerStartOption {
	out := []dto.ComputeContainerStartOption{{Kind: dto.ComputeContainerStartWait, Ahead: ahead}}
	if p.want.Machine {
		return out
	}
	free := map[string]int{} // the most free cards of a model on one node
	for _, n := range p.nodes {
		if why := p.refused[n.ID]; why != "" && why != NodeCards && why != NodeNotSelected {
			continue // it takes no compute container at all
		}
		onNode := map[string]int{}
		for _, c := range n.Cards {
			if c.Free {
				onNode[c.Model]++
			}
		}
		for model, count := range onNode {
			free[model] = max(free[model], count)
		}
	}
	if n := min(free[p.want.Model], p.want.Count-1); n > 0 {
		out = append(out, dto.ComputeContainerStartOption{Kind: dto.ComputeContainerStartFewer, Model: p.want.Model, Count: n})
	}
	var others []string
	for model, count := range free {
		if model != p.want.Model && count >= p.want.Count {
			others = append(others, model)
		}
	}
	slices.Sort(others)
	for _, model := range others {
		out = append(out, dto.ComputeContainerStartOption{Kind: dto.ComputeContainerStartOtherModel, Model: model, Count: p.want.Count})
	}
	return append(out, dto.ComputeContainerStartOption{Kind: dto.ComputeContainerStartCPUOnly})
}
