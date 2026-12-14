//go:build linux && dqlite && hamatrix

package cli

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// handoverAppName is the app A1 installs.
const handoverAppName = "handover-apps"

// handoverAppCompose is A1's app: a resident service without a web port
// (healthy while its container runs, so the recording runtime's container
// is all it needs) and a job that holds one card until it is canceled (its
// command names no port, so the recording runtime starts no engine for it
// and the container runs until it is stopped).
const handoverAppCompose = `name: ` + handoverAppName + `
x-gpuworks:
  schema: 2
  title: {en: Handover apps, zh: 交接应用}
  description: {en: A resident worker and a one-card job, zh: 常驻进程与单卡任务}
services:
  worker:
    image: example/handover-worker:1
    command: ["worker"]
  hold:
    image: example/handover-hold:1
    profiles: [job]
    command: ["hold"]
    x-gpuworks:
      job:
        title: {en: Hold a card, zh: 占用一张卡}
        gpus: {min: 1, exclusive: true}
`

// handoverAppJob is the job of handoverAppCompose.
const handoverAppJob = "hold"

// appRowBound is how long A1 waits for one thing the apps loop of the new
// leader must do.
const appRowBound = 3 * time.Minute

// appsAcrossTheEvent is A1: app instances, job runs and the claims of
// waiting runs are sent to the nodes by the leader's apps loop (the
// leader-only worker apps, internal/server/app/apps.go); a term that ends
// leaves them in the store and the next one carries on from there. The app
// (handoverAppCompose) is installed once, with an instance on the first
// node. Before each event, on the second node:
//   - a run H holds card X, running;
//   - a run W, created with a wait, waits for card X;
//   - a run F on card Y is created last, so it is sent to its node around
//     the event;
//   - and the instance is told to stop.
//
// After the event, whichever member leads:
//   - F runs on the second node from a container created once, none on the
//     first; H runs on from its one container; W has never been started;
//   - the instance is stopped on its node, its container not created again
//     while stopped; started, it runs from exactly one new container;
//   - H canceled, W is claimed for card X and runs from one container; no two
//     runs that have not ended hold one card, and the job's options offer
//     neither held card;
//   - the runs canceled and deleted, their containers leave the node.
//
// The check, or the event's cleanup, cancels and deletes the runs it made and
// starts the instance again.
func (c *handoverCluster) appsAcrossTheEvent(t *testing.T) func(t *testing.T) error {
	t.Helper()
	instance := c.appInstance(t)
	home, jobs := c.agents[0], c.agents[1]
	worker := proto.AppContainerPrefix + instance
	c.instanceRunning(t, instance, home)
	var made []string
	t.Cleanup(func() { c.dropRuns(t.Logf, made) })
	cards := c.idleJobCards(t, instance, jobs.uuid)
	if len(cards) < 2 {
		t.Fatalf("A1: %s has %d idle cards for the job, 2 wanted: %v", jobs.name, len(cards), cards)
	}
	x, y := cards[len(cards)-1], cards[len(cards)-2]
	start := func(card int, wait bool) dto.AppJobRun {
		t.Helper()
		req := dto.AppJobRunCreateRequest{Job: handoverAppJob, Params: map[string]string{}, NodeUUID: jobs.uuid, GPUIndexes: []int{card}}
		if wait {
			req.Wait = &dto.AppJobRunWait{TimeoutSeconds: 3600}
		}
		var run dto.AppJobRun
		if err := c.retrySetup(t.Logf, http.MethodPost, "/api/v1/app-instances/"+instance+"/job-runs", req, http.StatusCreated, &run, time.Minute); err != nil || run.ID == "" {
			t.Fatalf("A1: start a run of %s on %s card %d (wait %t): %v (%+v)", handoverAppJob, jobs.name, card, wait, err, run)
		}
		made = append(made, run.ID)
		return run
	}
	holder := start(x, false)
	c.eventually(t, "A1: the holding run "+holder.ID+" running on "+jobs.name, time.Minute, func() bool {
		run, err := c.appJobRun(holder.ID)
		return err == nil && run.State == proto.AppJobRunning && slices.Contains(jobs.running(), jobContainer(holder.ID))
	})
	waiter := start(x, true)
	if waiter.State != proto.AppJobWaiting {
		t.Fatalf("A1: a run asking for card %d, which %s holds, is %s, not waiting: %+v", x, holder.ID, waiter.State, waiter)
	}
	fresh := start(y, false)
	workerBefore := home.driver.Created(worker)
	if err := c.retrySetup(t.Logf, http.MethodPost, "/api/v1/app-instances/"+instance+"/stop", nil, http.StatusNoContent, nil, time.Minute); err != nil {
		t.Fatalf("A1: stop the instance %s: %v", instance, err)
	}
	t.Cleanup(func() {
		_ = c.retrySetup(t.Logf, http.MethodPost, "/api/v1/app-instances/"+instance+"/start", nil, http.StatusNoContent, nil, time.Minute)
	})
	c.arm("A1", func() (string, error) {
		runs := map[string]string{"holding": holder.ID, "waiting": waiter.ID, "fresh": fresh.ID}
		var seen []string
		for _, role := range []string{"holding", "waiting", "fresh"} {
			run, err := c.appJobRun(runs[role])
			if err != nil {
				return "", fmt.Errorf("read the %s run %s: %w", role, runs[role], err)
			}
			if proto.AppJobRunFinal(run.State) {
				return "", fmt.Errorf("the %s run %s has ended: %s (%+v)", role, run.ID, run.State, run.Failure)
			}
			seen = append(seen, fmt.Sprintf("%s %s %s", role, run.ID, run.State))
		}
		return fmt.Sprintf("on %s: %s; the instance %s is told to stop", jobs.name, strings.Join(seen, ", "), instance), nil
	})
	return func(t *testing.T) error {
		defer c.dropRuns(t.Logf, made)
		// F is sent to its node once, whichever term sent it.
		if err := c.appRunOn(fresh.ID, jobs, proto.AppJobRunning, []int{y}); err != nil {
			return fmt.Errorf("the run %s created just before the event: %w", fresh.ID, err)
		}
		// H runs on from its container; the new term's desired state does
		// not start it again, nor W, which waits.
		if err := c.appRunOn(holder.ID, jobs, proto.AppJobRunning, []int{x}); err != nil {
			return fmt.Errorf("the run %s holding card %d across the event: %w", holder.ID, x, err)
		}
		if run, err := c.appJobRun(waiter.ID); err != nil || run.State != proto.AppJobWaiting {
			return fmt.Errorf("the run %s waiting for card %d, which %s holds, is %+v after the event (%v)", waiter.ID, x, holder.ID, run, err)
		}
		if err := c.notStarted(waiter.ID); err != nil {
			return fmt.Errorf("the run %s waiting for card %d: %w", waiter.ID, x, err)
		}
		if err := c.cardsHeldOnce(instance, jobs.uuid); err != nil {
			return err
		}
		// The stop sent before the event reaches the node; the start sent
		// after it reaches the node through the new term's loop.
		if err := c.instanceState(instance, home, proto.AppStopped, false); err != nil {
			return fmt.Errorf("the instance %s told to stop before the event: %w", instance, err)
		}
		if n := home.driver.Created(worker); n != workerBefore {
			return fmt.Errorf("the instance %s's container was created %d times while it was told to stop, none expected", instance, n-workerBefore)
		}
		if err := c.retrySetup(t.Logf, http.MethodPost, "/api/v1/app-instances/"+instance+"/start", nil, http.StatusNoContent, nil, time.Minute); err != nil {
			return fmt.Errorf("start the instance %s after the event: %w", instance, err)
		}
		if err := c.instanceState(instance, home, proto.AppRunning, true); err != nil {
			return fmt.Errorf("the instance %s started after the event: %w", instance, err)
		}
		// The new term claims for W once H gives card X back.
		if err := c.retrySetup(t.Logf, http.MethodPost, "/api/v1/app-job-runs/"+holder.ID+"/cancel", nil, http.StatusOK, nil, time.Minute); err != nil {
			return fmt.Errorf("cancel the holding run %s: %w", holder.ID, err)
		}
		if err := c.appRunOn(waiter.ID, jobs, proto.AppJobRunning, []int{x}); err != nil {
			return fmt.Errorf("the run %s waiting for card %d, after %s was canceled: %w", waiter.ID, x, holder.ID, err)
		}
		if run, err := c.appJobRun(holder.ID); err != nil || run.State != proto.AppJobCanceled {
			return fmt.Errorf("the canceled run %s is %+v (%v)", holder.ID, run, err)
		}
		if err := c.cardsHeldOnce(instance, jobs.uuid); err != nil {
			return err
		}
		for _, id := range made {
			if n := jobs.driver.Created(jobContainer(id)); n != 1 {
				return fmt.Errorf("the run %s's container was created %d times on %s, once expected", id, n, jobs.name)
			}
			if n := home.driver.Created(jobContainer(id)); n != 0 {
				return fmt.Errorf("the run %s's container was created %d times on %s, which is not its node", id, n, home.name)
			}
		}
		if n := home.driver.Created(worker); n != workerBefore+1 {
			return fmt.Errorf("the instance %s's container was created %d times since it was told to stop, once (its start) expected", instance, n-workerBefore)
		}
		// Ended and deleted, the runs leave nothing on the node.
		if err := c.dropRunsErr(t.Logf, made); err != nil {
			return err
		}
		var left []string
		for deadline := time.Now().Add(appRowBound); ; time.Sleep(time.Second) {
			listed, err := jobs.driver.ListContainers(background())
			if err != nil {
				return err
			}
			left = left[:0]
			for _, id := range made {
				if slices.Contains(listed, jobContainer(id)) {
					left = append(left, id)
				}
			}
			if len(left) == 0 {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("the deleted runs %v still have containers on %s after %s", left, jobs.name, appRowBound)
			}
		}
		t.Logf("A1: on %s, %s (card %d) ran once, %s ran on across the event, %s was claimed card %d once %s was canceled; the instance %s stopped, then started once",
			jobs.name, fresh.ID, y, holder.ID, waiter.ID, x, holder.ID, instance)
		return nil
	}
}

// jobContainer is the recording runtime's id of a one-node run's container.
func jobContainer(runID string) string {
	return "recording-" + proto.AppJobContainerPrefix + runID
}

// appInstance installs A1's app and creates its instance on the first node
// once, returning the instance's ID. A setup an event cut off is done again
// by the next event.
func (c *handoverCluster) appInstance(t *testing.T) string {
	t.Helper()
	if c.appInstanceID != "" {
		return c.appInstanceID
	}
	var catalog dto.List[dto.AppCatalogEntry]
	c.api(t, http.MethodGet, "/api/v1/app-catalog", nil, http.StatusOK, &catalog)
	if !slices.ContainsFunc(catalog.Items, func(e dto.AppCatalogEntry) bool { return e.Name == handoverAppName }) {
		req := dto.AppImportRequest{Compose: handoverAppCompose, Grants: []string{}}
		c.api(t, http.MethodPost, "/api/v1/app-catalog", req, http.StatusCreated, nil)
	}
	var instances dto.List[dto.AppInstance]
	c.api(t, http.MethodGet, "/api/v1/app-instances", nil, http.StatusOK, &instances)
	for _, inst := range instances.Items {
		if inst.App == handoverAppName {
			c.appInstanceID = inst.ID
			return inst.ID
		}
	}
	var created dto.AppInstance
	c.api(t, http.MethodPost, "/api/v1/app-instances", dto.AppInstanceCreateRequest{App: handoverAppName, NodeUUID: c.agents[0].uuid}, http.StatusCreated, &created)
	if created.ID == "" {
		t.Fatalf("A1: the instance of %s was created without an ID: %+v", handoverAppName, created)
	}
	c.appInstanceID = created.ID
	return created.ID
}

// instanceRunning waits for the instance to run on its node, starting it
// when an earlier event's check left it stopped.
func (c *handoverCluster) instanceRunning(t *testing.T, id string, home *handoverAgent) {
	t.Helper()
	var detail dto.AppInstanceDetail
	c.api(t, http.MethodGet, "/api/v1/app-instances/"+id, nil, http.StatusOK, &detail)
	if detail.Desired == approw.DesiredStopped {
		c.api(t, http.MethodPost, "/api/v1/app-instances/"+id+"/start", nil, http.StatusNoContent, nil)
	}
	if err := c.instanceState(id, home, proto.AppRunning, true); err != nil {
		t.Fatalf("A1: before the event: %v", err)
	}
}

// instanceState waits up to appRowBound for the instance to be in state,
// read through any live member, and for its container to be running on
// home or not.
func (c *handoverCluster) instanceState(id string, home *handoverAgent, state string, running bool) error {
	container := "recording-" + proto.AppContainerPrefix + id
	var detail dto.AppInstanceDetail
	var err error
	for deadline := time.Now().Add(appRowBound); ; time.Sleep(time.Second) {
		err = c.try(http.MethodGet, "/api/v1/app-instances/"+id, nil, http.StatusOK, &detail)
		if err == nil && detail.State == state && slices.Contains(home.running(), container) == running {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not %s with its container running %t on %s within %s: state %s (code %q, message %q), containers %v (%v)",
				state, running, home.name, appRowBound, detail.State, detail.Code, detail.Message, home.running(), err)
		}
	}
}

// appJobRun reads one job run through any live member.
func (c *handoverCluster) appJobRun(id string) (dto.AppJobRun, error) {
	var run dto.AppJobRun
	err := c.try(http.MethodGet, "/api/v1/app-job-runs/"+id, nil, http.StatusOK, &run)
	return run, err
}

// appRunOn waits up to appRowBound for the run to be in state on node with
// exactly cards, its container running there.
func (c *handoverCluster) appRunOn(id string, node *handoverAgent, state string, cards []int) error {
	var run dto.AppJobRun
	var err error
	for deadline := time.Now().Add(appRowBound); ; time.Sleep(time.Second) {
		run, err = c.appJobRun(id)
		if err == nil && run.State == state && run.NodeUUID == node.uuid && slices.Equal(run.GPUIndexes, cards) &&
			slices.Contains(node.running(), jobContainer(id)) {
			return nil
		}
		if err == nil && proto.AppJobRunFinal(run.State) {
			return fmt.Errorf("it ended %s (%+v)", run.State, run.Failure)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not %s on %s with cards %v and its container running within %s: %s on %q with cards %v (wait reason %+v), containers %v (%v)",
				state, node.name, cards, appRowBound, run.State, run.NodeUUID, run.GPUIndexes, run.WaitReason, node.running(), err)
		}
	}
}

// notStarted says whether a run's container was created on any node.
func (c *handoverCluster) notStarted(id string) error {
	for _, a := range c.agents {
		if n := a.driver.Created(jobContainer(id)); n != 0 {
			return fmt.Errorf("its container was created %d times on %s while it waited", n, a.name)
		}
	}
	return nil
}

// cardsHeldOnce requires every card of node held by at most one of the
// instance's runs that have not ended (a waiting run holds none), and the
// job's options to offer none of those cards.
func (c *handoverCluster) cardsHeldOnce(instance, node string) error {
	var page dto.CursorPage[dto.AppJobRun]
	if err := c.try(http.MethodGet, "/api/v1/app-instances/"+instance+"/job-runs", nil, http.StatusOK, &page); err != nil {
		return fmt.Errorf("list the runs of %s: %w", instance, err)
	}
	held := map[int]string{}
	for _, run := range page.Items {
		if run.NodeUUID != node || run.State == proto.AppJobWaiting || proto.AppJobRunFinal(run.State) {
			continue
		}
		for _, card := range run.GPUIndexes {
			if other, ok := held[card]; ok {
				return fmt.Errorf("card %d of %s is held by both %s and %s", card, node, other, run.ID)
			}
			held[card] = run.ID
		}
	}
	idle, err := c.idleCards(instance, node)
	if err != nil {
		return err
	}
	for _, card := range idle {
		if run, ok := held[card]; ok {
			return fmt.Errorf("the job's options offer card %d of %s, which %s holds", card, node, run)
		}
	}
	return nil
}

// idleJobCards are the cards of node the job's options offer, in order.
func (c *handoverCluster) idleJobCards(t *testing.T, instance, node string) []int {
	t.Helper()
	cards, err := c.idleCards(instance, node)
	if err != nil {
		t.Fatalf("A1: %v", err)
	}
	return cards
}

func (c *handoverCluster) idleCards(instance, node string) ([]int, error) {
	var options dto.AppJobOptions
	if err := c.try(http.MethodGet, "/api/v1/app-instances/"+instance+"/job-options?job="+handoverAppJob, nil, http.StatusOK, &options); err != nil {
		return nil, fmt.Errorf("read the job's options: %w", err)
	}
	for _, n := range options.Nodes {
		if n.NodeUUID != node {
			continue
		}
		var cards []int
		for _, card := range n.Cards {
			if card.Eligible {
				cards = append(cards, card.Index)
			}
		}
		slices.Sort(cards)
		return cards, nil
	}
	return nil, fmt.Errorf("the job's options list no node %s", node)
}

// dropRuns cancels the runs that have not ended and deletes them all,
// logging what it could not do; for cleanups.
func (c *handoverCluster) dropRuns(logf func(format string, args ...any), ids []string) {
	if err := c.dropRunsErr(logf, ids); err != nil {
		logf("A1: %v", err)
	}
}

// dropRunsErr cancels the runs that have not ended, waits for them to end,
// and deletes them all.
func (c *handoverCluster) dropRunsErr(logf func(format string, args ...any), ids []string) error {
	var errs []error
	for _, id := range ids {
		run, err := c.appJobRun(id)
		var status *handoverStatusError
		if errors.As(err, &status) && status.code == http.StatusNotFound {
			continue
		}
		if err == nil && !proto.AppJobRunFinal(run.State) && run.State != proto.AppJobCanceling {
			if err := c.retrySetup(logf, http.MethodPost, "/api/v1/app-job-runs/"+id+"/cancel", nil, http.StatusOK, nil, time.Minute); err != nil {
				errs = append(errs, fmt.Errorf("cancel the run %s: %w", id, err))
				continue
			}
		}
		for deadline := time.Now().Add(appRowBound); ; time.Sleep(time.Second) {
			run, err = c.appJobRun(id)
			if err == nil && proto.AppJobRunFinal(run.State) {
				break
			}
			if time.Now().After(deadline) {
				errs = append(errs, fmt.Errorf("the run %s did not end within %s of its cancel: %+v (%v)", id, appRowBound, run, err))
				break
			}
		}
		if err := c.retrySetup(logf, http.MethodDelete, "/api/v1/app-job-runs/"+id, nil, http.StatusNoContent, nil, time.Minute); err != nil {
			errs = append(errs, fmt.Errorf("delete the run %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}
