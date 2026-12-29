//go:build linux && dqlite && hamatrix

package cli

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// The second node's cards and row W1's part of them: the two containers never
// fit together, and while either runs at least ten cards are left to the
// other rows.
const (
	queueNodeCards   = 24
	queueHolderCards = 12
	queueWaiterCards = 13
)

// computeContainerQueueAcrossTheEvent is W1: a compute container waits for cards
// another one holds when the leadership ends. Once the holder is deleted, the
// new leader must give its cards to the one that waits, exactly once, and its
// node must run it.
func (c *handoverCluster) computeContainerQueueAcrossTheEvent(t *testing.T) func(t *testing.T) error {
	t.Helper()
	node := c.agents[1]
	c.api(t, http.MethodPut, "/api/v1/compute-container-policy", map[string]any{"open": "all", "max_gpus": queueNodeCards * 2, "max_compute_containers": 100, "idle_hours": 0}, http.StatusOK, nil)
	suffix := time.Now().UnixNano()
	create := func(name string, cards int) string {
		var cc dto.ComputeContainer
		if err := c.retrySetup(t.Logf, http.MethodPost, "/api/v1/compute-containers", dto.ComputeContainerCreateRequest{
			Name: fmt.Sprintf("%s-%d", name, suffix), Image: "ubuntu:24.04", Wait: true,
			GPU: dto.ComputeContainerGPURequest{Count: cards, NodeUUID: node.uuid},
		}, http.StatusCreated, &cc, time.Minute); err != nil || cc.ID == "" {
			t.Fatalf("W1: create %s: %v", name, err)
		}
		return cc.ID
	}
	read := func(id string) (cc dto.ComputeContainer, err error) {
		err = c.try(http.MethodGet, "/api/v1/compute-containers/"+id, nil, http.StatusOK, &cc)
		return cc, err
	}
	// runs waits for id to run with cards, none of them twice.
	runs := func(id string, cards int, bound time.Duration) error {
		var last error
		for deadline := time.Now().Add(bound); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
			cc, err := read(id)
			switch held := slices.Compact(slices.Sorted(slices.Values(cc.GPU.Indexes))); {
			case err != nil:
				last = err
			case cc.State == proto.ComputeContainerRunning && len(held) == cards && slices.Contains(node.running(), "recording-"+proto.ComputeContainerPrefix+id):
				return nil
			default:
				last = fmt.Errorf("it is %s (%s %s) with cards %v", cc.State, cc.Code, cc.Message, held)
			}
		}
		return last
	}
	holder := create("holder", queueHolderCards)
	if err := runs(holder, queueHolderCards, 2*time.Minute); err != nil {
		t.Fatalf("W1: the container that holds the cards does not run: %v", err)
	}
	waiter := create("waiter", queueWaiterCards)
	c.arm("W1", func() (string, error) {
		cc, err := read(waiter)
		if err != nil {
			return "", err
		}
		if cc.State != proto.ComputeContainerWaiting || len(cc.GPU.Indexes) > 0 {
			return "", fmt.Errorf("the second container is %s with cards %v, want it waiting", cc.State, cc.GPU.Indexes)
		}
		return "a container waits for " + fmt.Sprint(queueWaiterCards) + " cards", nil
	})
	return func(t *testing.T) error {
		if err := runs(holder, queueHolderCards, 2*time.Minute); err != nil {
			return fmt.Errorf("W1: the container that held the cards did not keep running: %w", err)
		}
		remove := func(id string) error {
			return c.retrySetup(t.Logf, http.MethodDelete, "/api/v1/compute-containers/"+id, nil, 0, nil, time.Minute)
		}
		if err := remove(holder); err != nil {
			return fmt.Errorf("W1: delete the container that holds the cards: %w", err)
		}
		if err := runs(waiter, queueWaiterCards, 2*time.Minute); err != nil {
			return fmt.Errorf("W1: the cards came free and the container that waited did not get them: %w", err)
		}
		if err := remove(waiter); err != nil {
			return fmt.Errorf("W1: delete the container that waited: %w", err)
		}
		return nil
	}
}
