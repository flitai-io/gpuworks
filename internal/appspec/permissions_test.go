package appspec

import (
	"reflect"
	"testing"
)

func mustParseText(t *testing.T, text string) *Spec {
	t.Helper()
	spec, problems := Parse([]byte(text))
	if len(problems) > 0 {
		t.Fatalf("problems: %v\n%s", problems, text)
	}
	return spec
}

// Every capability is derived from the file alone, risky ones first, and an
// app that asks for nothing declares nothing.
func TestCapabilitiesAreReadFromTheFile(t *testing.T) {
	plain := mustParseText(t, doc("", webService()))
	if got := plain.Capabilities(); len(got) != 0 {
		t.Fatalf("a plain app declares %v", got)
	}
	everything := mustParseText(t, doc("data: {prefer: shared}",
		webService(
			`privileged: true`,
			`volumes: ["${GPUWORKS_APP_DATA:-./d}:/d"]`,
			`environment: {U: "${GPUWORKS_PLATFORM_URL:-}", T: "${GPUWORKS_PLATFORM_TOKEN:-}"}`,
			"x-gpuworks:",
			"  gateway: true",
			"  calls: true",
			"  sandbox: docker",
			"  platform: [jobs, models, workspaces, deployments, benchmarks, read]",
			"  web:",
			"    base_path: true",
			"    pages: [{key: run, path: /run, title: {en: Run, zh: 运行}}]",
			"  api: [{name: runs, path: /api/runs, title: {en: Runs, zh: 运行}}]",
		),
		jobService(nil, []string{"network: host", "nodes: {min: 1, max: 2}", "rdma: true"}),
	))
	var names []string
	var risky []bool
	for _, c := range everything.Capabilities() {
		names = append(names, c.Name)
		risky = append(risky, c.Risky)
	}
	if !reflect.DeepEqual(names, CapabilityNames()) {
		t.Fatalf("capabilities = %v, want every one: %v", names, CapabilityNames())
	}
	if !reflect.DeepEqual(risky, []bool{true, true, true, true, true, true, true, true, true, true, true, true, false, false, false, false, false, false}) {
		t.Fatalf("risky = %v", risky)
	}
	if !reflect.DeepEqual(everything.RiskyCapabilities(), []string{CapConsoleOrigin, CapGateway, CapCalls, CapSandbox, CapPlatformJobs, CapPrivileged, CapPlatformModels, CapRDMA, CapPlatformWorkspaces, CapPlatformDeployments, CapPlatformBenchmarks, CapPlatformRead}) {
		t.Fatalf("risky capabilities = %v", everything.RiskyCapabilities())
	}
	// A privileged job is privileged too; a job's gateway is the gateway.
	job := mustParseText(t, doc("", jobService([]string{"privileged: true"}, nil)))
	if !job.Declares(CapPrivileged) || !job.Declares(CapGPUs) || job.Declares(CapMultiNode) || job.Declares(CapHostNetwork) {
		t.Fatalf("job capabilities = %v", job.Capabilities())
	}
	for _, name := range CapabilityNames() {
		if !KnownCapability(name) {
			t.Fatalf("%s is not known", name)
		}
	}
	if KnownCapability("trusted") || RiskyCapability("data") || !RiskyCapability("privileged") {
		t.Fatal("capability vocabulary")
	}
}

func TestPlatformDeclaration(t *testing.T) {
	spec := mustParseText(t, doc("", webService(
		`environment: {U: "${GPUWORKS_PLATFORM_URL:-}", T: "${GPUWORKS_PLATFORM_TOKEN:-}"}`,
		"x-gpuworks: {platform: [jobs]}")))
	if res := spec.Resident(); !res.PlatformJobs() || !reflect.DeepEqual(res.Platform, []string{PlatformJobs}) {
		t.Fatalf("resident = %+v", res)
	}
	runProblemCases(t, []problemCase{
		{"unknown member", doc("", webService("x-gpuworks: {platform: [jobs, nodes]}")),
			[]string{"services.web.x-gpuworks.platform[1] " + CodePlatformMemberUnknown}},
		{"duplicate member", doc("", webService("x-gpuworks: {platform: [jobs, jobs]}")),
			[]string{"services.web.x-gpuworks.platform[1] " + CodePlatformMemberDuplicate}},
		{"empty", doc("", webService("x-gpuworks: {platform: []}")),
			[]string{"services.web.x-gpuworks.platform " + CodePlatformEmpty}},
		{"not a list", doc("", webService("x-gpuworks: {platform: jobs}")),
			[]string{"services.web.x-gpuworks.platform " + CodeWrongType}},
		{"variables need it", doc("", webService(`environment: {U: "${GPUWORKS_PLATFORM_URL:-}"}`)),
			[]string{"services.web.environment.U " + CodeVariableNeedsCapability}},
	})
	// A job may use the platform API (jobs and models) and call apps; its
	// declarations count as the app's capabilities.
	job := mustParseText(t, doc("", jobService(nil, nil)+"      platform: [jobs, models]\n      calls: true\n      gateway: true\n"))
	burn, _ := job.Service("burn")
	if !burn.PlatformJobs() || !burn.PlatformModels() || !burn.Calls || !burn.Gateway || !burn.Endpoint() {
		t.Fatalf("job = %+v", burn)
	}
	for _, c := range []string{CapPlatformJobs, CapPlatformModels, CapCalls, CapGateway} {
		if !job.Declares(c) {
			t.Fatalf("a job's %s is not declared: %v", c, job.Capabilities())
		}
	}
	if spec := mustParseText(t, doc("", webService(`environment: {U: "${GPUWORKS_PLATFORM_URL:-}"}`, "x-gpuworks: {platform: [models]}"))); !spec.Declares(CapPlatformModels) || spec.Declares(CapPlatformJobs) {
		t.Fatalf("models alone = %v", spec.Capabilities())
	}
}

func TestJobRDMAAndCancelGrace(t *testing.T) {
	spec := mustParseText(t, doc("", jobService(nil, []string{"rdma: true", "cancel_grace_seconds: 120"})))
	burn, _ := spec.Service("burn")
	if !burn.Job.RDMA || burn.Job.CancelGraceSeconds != 120 || !spec.Declares(CapRDMA) || !RiskyCapability(CapRDMA) {
		t.Fatalf("job = %+v, capabilities %v", burn.Job, spec.Capabilities())
	}
	plain := mustParseText(t, doc("", jobService(nil, nil)))
	if burn, _ := plain.Service("burn"); burn.Job.CancelGraceSeconds != DefaultCancelGrace || burn.Job.RDMA || plain.Declares(CapRDMA) {
		t.Fatalf("defaults = %+v", burn.Job)
	}
	at := "services.burn.x-gpuworks.job"
	runProblemCases(t, []problemCase{
		{"grace zero", doc("", jobService(nil, []string{"cancel_grace_seconds: 0"})), []string{at + ".cancel_grace_seconds " + CodeCancelGraceRange}},
		{"grace too long", doc("", jobService(nil, []string{"cancel_grace_seconds: 3601"})), []string{at + ".cancel_grace_seconds " + CodeCancelGraceRange}},
		{"grace not a number", doc("", jobService(nil, []string{"cancel_grace_seconds: soon"})), []string{at + ".cancel_grace_seconds " + CodeWrongType}},
		{"rdma not a boolean", doc("", jobService(nil, []string{"rdma: yes"})), []string{at + ".rdma " + CodeWrongType}},
	})
}

func TestPrivilegedIsADeclaredCapability(t *testing.T) {
	for _, text := range []string{
		doc("", webService("privileged: true")),
		doc("", jobService([]string{"privileged: true"}, nil)),
	} {
		spec := mustParseText(t, text)
		if !spec.Declares(CapPrivileged) {
			t.Fatalf("not privileged:\n%s", text)
		}
	}
	if spec := mustParseText(t, doc("", webService("privileged: false"))); spec.Declares(CapPrivileged) {
		t.Fatal("privileged: false declares the capability")
	}
	runProblemCases(t, []problemCase{
		{"not a boolean", doc("", webService("privileged: x")), []string{"services.web.privileged " + CodeWrongType}},
	})
}

func TestGPUVendorsAndMemory(t *testing.T) {
	spec := mustParseText(t, doc("", jobService(nil, []string{"gpus: {min: 1, vendors: [nvidia, ascend], min_memory_gib: 40}"})))
	g := spec.Jobs()[0].Job.GPUs
	if !reflect.DeepEqual(g.Vendors, []string{"nvidia", "ascend"}) || g.MinMemoryGiB != 40 || g.MinMemoryBytes() != 40<<30 {
		t.Fatalf("gpus = %+v", g)
	}
	if !g.AcceptsVendor("ascend") || g.AcceptsVendor("amd") || !(GPURequest{}).AcceptsVendor("amd") {
		t.Fatal("AcceptsVendor")
	}
	// Which names are vendors is the caller's to say (Lint); Parse takes
	// any well-formed one.
	unknown := doc("", jobService(nil, []string{"gpus: {vendors: [nvidia, tpu]}"}))
	if _, problems := Parse([]byte(unknown)); len(problems) != 0 {
		t.Fatalf("parse: %v", problems)
	}
	if spec, problems := Lint([]byte(unknown), []string{"nvidia", "ascend"}); spec != nil || len(problems) != 1 ||
		problems[0].Path != "services.burn.x-gpuworks.job.gpus.vendors[1]" || problems[0].Code != CodeGPUsVendor || problems[0].Params["vendor"] != "tpu" || problems[0].Line == 0 {
		t.Fatalf("lint: %v", problems)
	}
	if spec, problems := Lint([]byte(unknown), []string{"nvidia", "tpu"}); spec == nil || len(problems) != 0 {
		t.Fatalf("lint of known vendors: %v", problems)
	}
	runProblemCases(t, []problemCase{
		{"not a vendor name", doc("", jobService(nil, []string{"gpus: {vendors: [nvidia, NVIDIA]}"})),
			[]string{"services.burn.x-gpuworks.job.gpus.vendors[1] " + CodeGPUsVendor}},
		{"duplicate vendor", doc("", jobService(nil, []string{"gpus: {vendors: [nvidia, nvidia]}"})),
			[]string{"services.burn.x-gpuworks.job.gpus.vendors[1] " + CodeGPUsVendor}},
		{"no vendor", doc("", jobService(nil, []string{"gpus: {vendors: []}"})),
			[]string{"services.burn.x-gpuworks.job.gpus.vendors " + CodeGPUsVendor}},
		{"negative memory", doc("", jobService(nil, []string{"gpus: {min_memory_gib: -1}"})),
			[]string{"services.burn.x-gpuworks.job.gpus.min_memory_gib " + CodeGPUsMemory}},
		{"memory not an integer", doc("", jobService(nil, []string{"gpus: {min_memory_gib: 1.5}"})),
			[]string{"services.burn.x-gpuworks.job.gpus.min_memory_gib " + CodeWrongType}},
	})
}
