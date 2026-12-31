package computecontainer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Moving a compute container to another node: a new one is made there, takes a
// copy of the files and is started; the first one stays, stopped, for its owner
// to delete. The rows say how far a move is and what is left to do follows from
// what the nodes have, so that a move goes on after the server started anew. A
// data volume whose copy was cut short is copied again from the beginning.

// Move makes a compute container like id on another node and has id's files
// copied to it.
func (s *Service) Move(ctx context.Context, c Caller, id string, req dto.ComputeContainerMoveRequest) (ccrow.ComputeContainer, error) {
	cc, err := s.Allow(c, id, ActionMove)
	if err == nil {
		err = s.hostOpen(cc.Privileged)
	}
	if err != nil {
		return cc, err
	}
	if req.Name != "" {
		if err := checkName("name", req.Name); err != nil {
			return cc, err
		}
	}
	if req.GPU == nil {
		cc.Want.NodeID, cc.Want.Indexes = 0, nil // they are this node's
	}
	asked, err := s.askedAnew(ctx, cc, req.GPU, req.Size)
	if err != nil {
		return cc, err
	}
	if len(asked.Indexes) > 0 {
		return cc, invalid("gpu.gpu_indexes", ReasonConflict) // no card is taken before the files are there
	}
	volume, err := s.volumeOf(cc)
	if err != nil {
		return cc, err
	}
	from := origin{nodeID: cc.NodeID}
	if volume != nil {
		if volume.NodeID != 0 && volume.UsedBytes != nil { // a shared one is not copied
			from.bytes = *volume.UsedBytes
		}
		volume.NodeID = 0 // the copy can be anywhere its storage is
	}
	anew := cc
	anew.Created, anew.Image = false, ""
	p, err := s.plan(ctx, s.Store.ComputeContainerPolicy(), anew, volume, asked, from)
	if err != nil {
		return cc, err
	}
	claim, err := p.claim(s, c, false)
	if err != nil {
		return cc, err
	}
	want := claim.Want
	want.NodeID = claim.Candidates[0].NodeID
	out, err := c.Writes(cc.TenantID).MoveComputeContainer(id, ccrow.Move{Name: req.Name, Want: want, Quota: claim.Quota})
	if req.Name != "" {
		cc.Name = req.Name // what a refusal names
	}
	return out, refusal(cc, err)
}

const (
	// movesAtOnce bounds the moves that copy at the same time.
	movesAtOnce = 32
	// moveLook is how often a move looks whether a node is done.
	moveLook = 2 * time.Second
	// eraseTimeout bounds the removal of what a copy cut short left.
	eraseTimeout = 10 * time.Minute
)

// moves are those this server works on.
type moves struct {
	mu   sync.Mutex
	byID map[string]dto.ComputeContainerMoveProgress
}

func newMoves() *moves { return &moves{byID: map[string]dto.ComputeContainerMoveProgress{}} }

func (m *moves) begin(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, on := m.byID[id]; on || len(m.byID) >= movesAtOnce {
		return false
	}
	m.byID[id] = dto.ComputeContainerMoveProgress{}
	return true
}

func (m *moves) at(id string, p dto.ComputeContainerMoveProgress) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, on := m.byID[id]; on {
		m.byID[id] = p
	}
}

// told answers what tells how many bytes of p's step are done. A total they pass
// was measured too early, or counts the holes of files; it is not shown any more.
func (m *moves) told(id string, p dto.ComputeContainerMoveProgress) func(bytes int64) {
	return func(bytes int64) {
		p.BytesDone = bytes
		if p.BytesTotal != nil && bytes > *p.BytesTotal {
			p.BytesTotal = nil
		}
		m.at(id, p)
	}
}

func (m *moves) end(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byID, id)
}

func (m *moves) progress(id string) dto.ComputeContainerMoveProgress {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byID[id]
}

// startMoves goes on with every move no goroutine of this server works on.
func (s *Service) startMoves(ctx context.Context, work *sync.WaitGroup) error {
	moving, err := s.Store.MovingComputeContainersAcrossTenants()
	if err != nil {
		return err
	}
	for _, cc := range moving {
		if !s.moves.begin(cc.ID) {
			continue
		}
		work.Go(func() {
			defer s.moves.end(cc.ID)
			s.warn(ctx, "move a compute container", s.move(ctx, cc), "compute_container", cc.ID, "from", cc.MovesFrom)
		})
	}
	return nil
}

// errMoveLater: a node is away, or the server relays as much as it may.
var errMoveLater = errors.New("the move goes on later")

// move brings the files of cc.MovesFrom to cc and starts it. What cannot be
// done now is left to a later pass; what failed ends the move and says why.
func (s *Service) move(ctx context.Context, cc ccrow.ComputeContainer) error {
	err := s.takeFiles(ctx, cc)
	if err == nil {
		err = s.arrive(ctx, cc)
	}
	switch {
	case err == nil, errors.Is(err, errMoveLater), errors.Is(err, messages.ErrPeerRelayBusy), ctx.Err() != nil:
		return nil //nolint:nilerr // It is done, was given up, or a later pass goes on.
	}
	if both, nodesErr := s.moveNodes(cc.MovesFrom, cc); nodesErr == nil && !both.connected(s) {
		return nil //nolint:nilerr // A node went away in the middle; a later pass goes on.
	}
	// One deleted meanwhile is left alone.
	return errors.Join(err, s.InTenant(cc.TenantID).FailComputeContainerMove(cc.ID, shortened(err.Error())))
}

// shortened is a message as long as a row keeps it.
func shortened(message string) string {
	if r := []rune(message); len(r) > 480 {
		return string(r[:480])
	}
	return message
}

// moveNodes are the nodes of a move, by UUID.
type moveNodes struct{ source, target string }

func (n moveNodes) connected(s *Service) bool {
	return s.Nodes.HasCap(n.source, proto.CapComputeContainers) && s.Nodes.HasCap(n.target, proto.CapComputeContainers)
}

func (s *Service) moveNodes(from string, cc ccrow.ComputeContainer) (moveNodes, error) {
	source, err := s.InTenant(cc.TenantID).ComputeContainer(from)
	if err != nil {
		return moveNodes{}, err
	}
	names, err := s.Store.ComputeContainerNodeNames([]uint{source.NodeID, cc.NodeID})
	if err != nil {
		return moveNodes{}, err
	}
	out := moveNodes{source: names[source.NodeID].UUID, target: names[cc.NodeID].UUID}
	if out.source == "" || out.target == "" {
		return out, errors.New("a node of the move was deleted")
	}
	return out, nil
}

// takeFiles copies the system disk, then the data volume: the volume is the one
// step that starts anew when it is cut short, so it comes last.
func (s *Service) takeFiles(ctx context.Context, cc ccrow.ComputeContainer) error {
	nodes, err := s.moveNodes(cc.MovesFrom, cc)
	if err != nil {
		return err
	}
	if !nodes.connected(s) {
		return errMoveLater
	}
	if err := s.takeSystemDisk(ctx, nodes, cc); err != nil {
		return err
	}
	return s.takeVolume(ctx, nodes, cc)
}

func (s *Service) takeSystemDisk(ctx context.Context, nodes moveNodes, cc ccrow.ComputeContainer) error {
	s.moves.at(cc.ID, dto.ComputeContainerMoveProgress{Step: dto.ComputeContainerMoveSaving})
	image, err := s.savedFor(ctx, nodes, cc)
	if err != nil || slices.Contains(image.NodeIDs, cc.NodeID) {
		return err
	}
	progress := dto.ComputeContainerMoveProgress{Step: dto.ComputeContainerMoveSystemDisk, BytesTotal: &image.SizeBytes}
	s.moves.at(cc.ID, progress)
	err = s.Transfers.CopyImage(ctx, image.ID, nodes.source, nodes.target, s.moves.told(cc.ID, progress))
	if err != nil {
		return fmt.Errorf("copy the system disk: %w", err)
	}
	return nil
}

// savedFor waits until the source saved the image cc starts from.
func (s *Service) savedFor(ctx context.Context, nodes moveNodes, cc ccrow.ComputeContainer) (ccrow.SavedImage, error) {
	for {
		images, err := s.InTenant(cc.TenantID).SavedImages(cc.UserID)
		if err != nil {
			return ccrow.SavedImage{}, err
		}
		if at := slices.IndexFunc(images, func(i ccrow.SavedImage) bool { return i.Ref == cc.Image && !i.Deleting }); at >= 0 {
			return images[at], nil
		}
		source, err := s.InTenant(cc.TenantID).ComputeContainer(cc.MovesFrom)
		if err != nil {
			return ccrow.SavedImage{}, err
		}
		if source.Snapshot.State != proto.ComputeContainerSnapshotRunning {
			return ccrow.SavedImage{}, errors.New("save the system disk: " + source.Snapshot.Message)
		}
		if !nodes.connected(s) {
			return ccrow.SavedImage{}, errMoveLater
		}
		if err := pause(ctx, moveLook); err != nil {
			return ccrow.SavedImage{}, err
		}
		if err := s.stillMoves(cc); err != nil {
			return ccrow.SavedImage{}, err
		}
	}
}

// stillMoves ends the work on a move that was given up (errMoveLater: there is
// nothing left to do).
func (s *Service) stillMoves(cc ccrow.ComputeContainer) error {
	now, err := s.InTenant(cc.TenantID).ComputeContainer(cc.ID)
	if errors.Is(err, ccrow.ErrNotFound) || (err == nil && now.State != proto.ComputeContainerMoving) {
		return errMoveLater
	}
	return err
}

func (s *Service) takeVolume(ctx context.Context, nodes moveNodes, cc ccrow.ComputeContainer) error {
	if err := s.stillMoves(cc); err != nil || cc.VolumeID == "" {
		return err // a shared volume stays where it is
	}
	source, err := s.InTenant(cc.TenantID).ComputeContainer(cc.MovesFrom)
	if err != nil {
		return err
	}
	from, err := s.volumeOf(source)
	if err != nil {
		return err
	}
	to, err := s.volumeOf(cc)
	if err != nil {
		return err
	}
	if from == nil {
		return errors.New("the data volume to copy is gone")
	}
	progress := dto.ComputeContainerMoveProgress{Step: dto.ComputeContainerMoveVolume, BytesTotal: from.UsedBytes}
	s.moves.at(cc.ID, progress)
	if err := s.eraseCopy(ctx, nodes.target, *to); err != nil {
		return fmt.Errorf("empty the new data volume: %w", err)
	}
	err = s.Transfers.CopyVolume(ctx, nodes.source, nodes.target, volumeMount(*from), volumeMount(*to), s.moves.told(cc.ID, progress))
	if err != nil {
		// The target would go on waiting for the rest, and keep what it has.
		s.warn(ctx, "remove the part of a data volume that was copied", s.eraseCopy(ctx, nodes.target, *to), "volume", to.ID)
		return fmt.Errorf("copy the data volume: %w", err)
	}
	return nil
}

// eraseCopy removes what an earlier copy left of volume v, and ends one that
// still runs.
func (s *Service) eraseCopy(ctx context.Context, node string, v ccrow.Volume) error {
	ctx, cancel := context.WithTimeout(ctx, eraseTimeout)
	defer cancel()
	for {
		done, err := s.askVolumeFiles(ctx, node, v, proto.ComputeContainerVolumeErased)
		if err != nil || done {
			return err
		}
		if err := pause(ctx, moveLook); err != nil {
			return err
		}
	}
}

// arrive starts cc, which has the files, or queues it. One that may not start
// now, for its owner's quota or a node closed meanwhile, stays stopped with them.
func (s *Service) arrive(ctx context.Context, cc ccrow.ComputeContainer) error {
	claim, err := s.arrival(ctx, cc)
	if err == nil {
		err = s.InTenant(cc.TenantID).ArriveComputeContainer(cc.ID, &claim)
	}
	if err == nil || errors.Is(err, ccrow.ErrState) || errors.Is(err, ccrow.ErrNotFound) {
		return nil // done, or given up meanwhile
	}
	s.warn(ctx, "start a moved compute container", err, "compute_container", cc.ID)
	return s.InTenant(cc.TenantID).ArriveComputeContainer(cc.ID, nil)
}

func (s *Service) arrival(ctx context.Context, cc ccrow.ComputeContainer) (ccrow.Claim, error) {
	if err := s.hostOpen(cc.Privileged); err != nil {
		return ccrow.Claim{}, err
	}
	volume, err := s.volumeOf(cc)
	if err != nil {
		return ccrow.Claim{}, err
	}
	p, err := s.plan(ctx, s.Store.ComputeContainerPolicy(), cc, volume, cc.Want, origin{})
	if err != nil {
		return ccrow.Claim{}, err
	}
	return p.claim(s, Caller{TenantID: cc.TenantID, UserID: cc.UserID}, true)
}

// pause waits for d unless ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
