package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A job that declares gateway, calls or platform runs on the node's
// network whether or not its file says network: host: its endpoint is on
// the node's loopback. A job that declares none of them runs where its
// file says. The capability list says the same.
func TestJobsThatUseTheNodeEndpointRunOnTheHostNetwork(t *testing.T) {
	for _, tc := range []struct {
		name, xgw, network string
		grants             []string
		host               bool
	}{
		{"nothing", "", "", nil, false},
		{"nothing, host asked", "", "network: host", nil, true},
		{"gateway", "gateway: true", "", []string{appspec.CapGateway}, true},
		{"calls", "calls: true", "", []string{appspec.CapCalls}, true},
		{"platform", "platform: [models]", "", []string{appspec.CapPlatformModels}, true},
		{"gateway, host asked", "gateway: true", "network: host", []string{appspec.CapGateway}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := "name: probe\n" +
				"x-gpuworks: {schema: 2, title: {en: P, zh: P}, description: {en: P, zh: P}}\n" +
				"services:\n" +
				"  probe:\n" +
				"    image: example/probe:1\n" +
				"    profiles: [job]\n" +
				"    x-gpuworks:\n"
			if tc.xgw != "" {
				file += "      " + tc.xgw + "\n"
			}
			file += "      job:\n" +
				"        title: {en: Probe, zh: Probe}\n" +
				"        gpus: {min: 0}\n"
			if tc.network != "" {
				file += "        " + tc.network + "\n"
			}
			spec, problems := appspec.Lint([]byte(file), nil)
			if len(problems) > 0 {
				t.Fatalf("file: %+v", problems)
			}
			if got := spec.Declares(appspec.CapHostNetwork); got != tc.host {
				t.Fatalf("host_network listed = %v, want %v (%v)", got, tc.host, spec.Capabilities())
			}
			app := approw.App{Name: "probe", Grants: tc.grants}
			run := approw.JobRun{ID: "jobrun-0123456789ab", InstanceID: "app-0123456789ab", App: "probe", Job: "probe"}
			rank := approw.JobRank{EndpointPort: 30123}
			out, err := renderJobRun(app, spec, approw.Instance{ID: run.InstanceID}, run, rank, nil, jobNode{name: "n1"})
			if err != nil {
				t.Fatal(err)
			}
			if out.HostNetwork != tc.host {
				t.Fatalf("host network = %v, want %v", out.HostNetwork, tc.host)
			}
		})
	}
}
