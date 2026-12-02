//go:build docker

package l3

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/proto"
)

// An app whose health path wants an identity answers the probe 401: on the
// real docker runtime the instance reports that it waits for its health
// path and that the probe saw 401, then fails APP_UNHEALTHY carrying the
// 401. The container stays for its logs (which show the refused probes)
// until the instance is removed. The health timeout is the rig's Config
// (the agent's own seam), not a production setting.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppUnhealthyReportsWhatTheProbeSaw -v
func TestDockerAppUnhealthyReportsWhatTheProbeSaw(t *testing.T) {
	rig := newAppRig(t, func(c *apps.Config) {
		c.HealthTimeout = 4 * time.Second
		c.BackoffBase = time.Minute // no second attempt replaces the container during the case
		c.BackoffMax = time.Minute
	})
	id := newAppID(t)
	spec := rig.spec(t, id)
	spec.Command = append(spec.Command, "--health-status", "401")
	name := apps.ContainerName(id)

	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	waiting := rig.waitStatus(id, 90*time.Second, "waiting for the health path with 401 seen", func(st proto.AppStatus) bool {
		return st.State == proto.AppStarting && st.Step == proto.AppStepAwaitingHealth && st.Probe != nil && st.Probe.Status == 401
	})
	if !strings.Contains(waiting.Message, "/health on port") {
		t.Fatalf("waiting message = %q", waiting.Message)
	}
	failed := rig.waitStatus(id, 30*time.Second, "APP_UNHEALTHY", func(st proto.AppStatus) bool {
		return st.State == proto.AppFailed && st.Code == proto.ErrorAppUnhealthy
	})
	if failed.Probe == nil || *failed.Probe != (proto.AppProbe{Status: 401}) {
		t.Fatalf("unhealthy probe = %+v (%q)", failed.Probe, failed.Message)
	}
	if info := inspectContainer(t, name); !info.State.Running {
		t.Fatalf("the unhealthy container is not kept running for its logs: %+v", info.State)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var logs bytes.Buffer
	if err := rig.m.StreamLogs(ctx, id, false, &logs); err != nil {
		t.Fatalf("logs: %v", err)
	}
	if !strings.Contains(logs.String(), "health check answered 401") {
		t.Fatalf("logs = %q", logs.String())
	}

	rig.m.ApplyUpdate(nil, []string{id})
	rig.waitStatus(id, 60*time.Second, "removed", func(st proto.AppStatus) bool { return st.State == proto.AppStopped })
	if containerExists(name) {
		t.Fatal("the removed instance's container is still there")
	}
}
