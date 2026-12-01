package appspec

import (
	"reflect"
	"strings"
	"testing"
)

// multiJob is a job that may span 1 to 4 nodes and passes every rank
// variable with its one-node default; env and job lines replace the pieces.
func multiJob(env string, job ...string) string {
	if env == "" {
		env = `{NNODES: "${NNODES:-1}", NODE_RANK: "${NODE_RANK:-0}", NODE_ADDR: "${NODE_ADDR:-127.0.0.1}", ` +
			`MASTER_ADDR: "${MASTER_ADDR:-127.0.0.1}", MASTER_PORT: "${MASTER_PORT:-29500}"}`
	}
	if len(job) == 0 {
		job = []string{"network: host", "nodes: {min: 1, max: 4}"}
	}
	return jobBlock{env: env, params: "-", job: job}.yaml()
}

func TestNodesParse(t *testing.T) {
	job := func(lines ...string) string { return doc("", jobBlock{env: "-", params: "-", job: lines}.yaml()) }
	for _, tc := range []struct {
		name string
		yaml string
		want NodeRange
	}{
		{"absent", job(), NodeRange{1, 1}},
		{"min and max", job("network: host", "nodes: {min: 2, max: 8}"), NodeRange{2, 8}},
		{"max only", job("network: host", "nodes: {max: 4}"), NodeRange{1, 4}},
		{"min only", job("network: host", "nodes: {min: 3}"), NodeRange{3, 3}},
		{"empty mapping", job("nodes: {}"), NodeRange{1, 1}},
		{"the limit", job("network: host", "nodes: {max: 64}"), NodeRange{1, MaxJobNodes}},
		{"one node needs no network", job("nodes: {min: 1, max: 1}"), NodeRange{1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := mustParse(t, []byte(tc.yaml))
			j := spec.Jobs()[0].Job
			if j.Nodes != tc.want || j.MultiNode() != (tc.want.Max > 1) {
				t.Fatalf("nodes = %+v multi=%v, want %+v", j.Nodes, j.MultiNode(), tc.want)
			}
		})
	}
}

func TestNodesProblems(t *testing.T) {
	job := func(lines ...string) string { return doc("", jobBlock{env: "-", params: "-", job: lines}.yaml()) }
	at := "services.burn.x-gpuworks.job.nodes"
	runProblemCases(t, []problemCase{
		{"min 0", job("network: host", "nodes: {min: 0, max: 2}"), []string{at + ".min " + CodeNodesMin}},
		{"negative min", job("nodes: {min: -1}"), []string{at + ".min " + CodeNodesMin}},
		{"max below min", job("network: host", "nodes: {min: 4, max: 2}"), []string{at + ".max " + CodeNodesRange}},
		{"max 0", job("nodes: {max: 0}"), []string{at + ".max " + CodeNodesRange}},
		{"max above the limit", job("network: host", "nodes: {max: 65}"), []string{at + ".max " + CodeNodesMax}},
		{"min as text", job("nodes: {min: two}"), []string{at + ".min " + CodeWrongType}},
		{"max as a float", job("nodes: {max: 2.5}"), []string{at + ".max " + CodeWrongType}},
		{"nodes as a number", job("nodes: 2"), []string{at + " " + CodeWrongType}},
		{"unknown key", job("network: host", "nodes: {max: 2, step: 2}"), []string{at + ".step " + CodeExtensionKeyUnknown}},
		{"several nodes without the host network", job("nodes: {max: 2}"), []string{at + " " + CodeNodesNeedHostNetwork}},
		{"several nodes on another network", job("network: bridge", "nodes: {max: 2}"), []string{"services.burn.x-gpuworks.job.network " + CodeNetworkUnsupported}},
		{"a bad range hides what follows from it", doc("", multiJob("", "nodes: {min: 0, max: 2}")),
			[]string{at + ".min " + CodeNodesMin}},
	})
}

func TestNodesProblemParams(t *testing.T) {
	_, ps := Parse([]byte(doc("", jobBlock{env: "-", params: "-", job: []string{"network: host", "nodes: {max: 65}"}}.yaml())))
	if len(ps) != 1 || !reflect.DeepEqual(ps[0].Params, map[string]string{"max": "65", "limit": "64"}) {
		t.Fatalf("problems = %v", ps)
	}
	_, ps = Parse([]byte(doc("", jobBlock{env: "-", params: "-", job: []string{"network: host", "nodes: {min: 4, max: 2}"}}.yaml())))
	if len(ps) != 1 || !reflect.DeepEqual(ps[0].Params, map[string]string{"min": "4", "max": "2"}) {
		t.Fatalf("problems = %v", ps)
	}
	_, ps = Parse([]byte(doc("", jobBlock{env: "-", params: "-", job: []string{"nodes: {min: 0}"}}.yaml())))
	if len(ps) != 1 || !reflect.DeepEqual(ps[0].Params, map[string]string{"min": "0"}) {
		t.Fatalf("problems = %v", ps)
	}
}

func TestRankVariables(t *testing.T) {
	// A multi-node job may use every rank variable in environment, command and
	// entrypoint.
	spec := mustParse(t, []byte(doc("", multiJob("", "network: host", "nodes: {max: 4}")+"")))
	if !spec.Jobs()[0].Job.MultiNode() {
		t.Fatal("not multi-node")
	}
	listForm := doc("", jobBlock{
		env: "-", params: "-",
		svc: []string{`entrypoint: ["run", "--nodes", "${NNODES:-1}"]`, `command: ["--rank", "${NODE_RANK:-0}", "--addr", "${MASTER_ADDR:-127.0.0.1}:${MASTER_PORT:-29500}", "--me", "${NODE_ADDR:-127.0.0.1}"]`},
		job: []string{"network: host", "nodes: {max: 2}"},
	}.yaml())
	mustParse(t, []byte(listForm))
	stringForm := doc("", jobBlock{
		env: "-", params: "-",
		svc: []string{`command: "run --nodes ${NNODES:-1} --rank ${NODE_RANK:-0} --addr ${MASTER_ADDR:-127.0.0.1}"`},
		job: []string{"network: host", "nodes: {max: 2}"},
	}.yaml())
	mustParse(t, []byte(stringForm))

	envAt := "services.burn.environment."
	one := func(env string, job ...string) string { return doc("", multiJob(env, job...)) }
	runProblemCases(t, []problemCase{
		{"resident service", doc("", webService(`environment: {N: "${NNODES:-1}"}`)),
			[]string{"services.web.environment.N " + CodeRankVariableSingleNode}},
		{"single-node job", doc("", jobBlock{env: `{N: "${NNODES:-1}"}`, params: "-", job: []string{"network: host"}}.yaml()),
			[]string{"services.burn.environment.N " + CodeRankVariableSingleNode}},
		{"job with nodes max 1", doc("", jobBlock{env: `{N: "${NODE_RANK:-0}"}`, params: "-", job: []string{"nodes: {max: 1}"}}.yaml()),
			[]string{"services.burn.environment.N " + CodeRankVariableSingleNode}},
		{"no default", one(`{N: "${MASTER_ADDR}"}`), []string{envAt + "N " + CodePlatformDefaultMissing}},
		{"differing defaults", one(`{A: "${MASTER_PORT:-1}", B: "${MASTER_PORT:-2}"}`), []string{envAt + "B " + CodePlatformDefaultDiffers}},
		{"NNODES default not 1", one(`{N: "${NNODES:-2}"}`), []string{envAt + "N " + CodeRankDefault}},
		{"NNODES default empty", one(`{N: "${NNODES:-}"}`), []string{envAt + "N " + CodeRankDefault}},
		{"NODE_RANK default not 0", one(`{N: "${NODE_RANK:-1}"}`), []string{envAt + "N " + CodeRankDefault}},
		{"default with blanks in a string command", doc("", jobBlock{
			env: "-", params: "-", svc: []string{`command: "run ${MASTER_ADDR:-a b}"`}, job: []string{"network: host", "nodes: {max: 2}"},
		}.yaml()), []string{"services.burn.command " + CodeCommandDefault}},
		{"rank variable as a volume source", doc("data: {prefer: shared}", jobBlock{
			env: "-", params: "-", svc: []string{`volumes: ["${NODE_ADDR:-x}:/data"]`}, job: []string{"network: host", "nodes: {max: 2}"},
		}.yaml()), []string{"services.burn.volumes[0] " + CodeVolumeSource}},
		{"param named like a rank variable", doc("", jobBlock{
			env: `{MASTER_PORT: "${MASTER_PORT:-1}"}`, params: "[{name: MASTER_PORT, type: int, default: 1}]", job: []string{"network: host", "nodes: {max: 2}"},
		}.yaml()), []string{"services.burn.x-gpuworks.job.params[0].name " + CodeParamNameRank}},
		{"param named NNODES on a single-node job", doc("", jobBlock{
			env: `{N: "${NNODES:-1}"}`, params: "[{name: NNODES, type: int, default: 1}]",
		}.yaml()), []string{
			"services.burn.environment.N " + CodeRankVariableSingleNode,
			"services.burn.x-gpuworks.job.params[0].name " + CodeParamNameRank,
		}},
	})

	// The offending variable and the numbers are carried as parameters.
	_, ps := Parse([]byte(one(`{N: "${NODE_RANK:-1}"}`)))
	if len(ps) != 1 || !reflect.DeepEqual(ps[0].Params, map[string]string{"variable": "NODE_RANK", "want": "0", "written": "1"}) {
		t.Fatalf("problems = %v", ps)
	}
	_, ps = Parse([]byte(doc("", webService(`environment: {N: "${NNODES:-1}"}`))))
	if len(ps) != 1 || !reflect.DeepEqual(ps[0].Params, map[string]string{"variable": "NNODES", "service": "web"}) {
		t.Fatalf("problems = %v", ps)
	}
}

func TestResolveRankVariables(t *testing.T) {
	text := doc("", jobBlock{
		env:    `{NNODES: "${NNODES:-1}", NODE_RANK: "${NODE_RANK:-0}", ADDR: "${NODE_ADDR:-127.0.0.1}", MASTER: "${MASTER_ADDR:-127.0.0.1}:${MASTER_PORT:-29500}"}`,
		svc:    []string{`command: ["run", "${NNODES:-1}", "${NODE_RANK:-0}", "${MASTER_ADDR:-127.0.0.1}", "${MASTER_PORT:-29500}"]`},
		params: "-", job: []string{"network: host", "nodes: {max: 4}"},
	}.yaml()) + webService(`environment: {PLAIN: x}`)
	spec := mustParse(t, []byte(text))

	// Without rank values every reference takes its written default.
	got, ps := spec.Resolve("burn", Values{}, nil)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	wantEnv := []EnvVar{{"NNODES", "1"}, {"NODE_RANK", "0"}, {"ADDR", "127.0.0.1"}, {"MASTER", "127.0.0.1:29500"}}
	if !reflect.DeepEqual(got.Environment, wantEnv) || !reflect.DeepEqual(got.Command, []string{"run", "1", "0", "127.0.0.1", "29500"}) {
		t.Fatalf("defaults: env %v command %v", got.Environment, got.Command)
	}

	// With them, exactly the values given.
	rank := &RankValues{NNodes: 3, NodeRank: 2, NodeAddr: "10.1.0.12", MasterAddr: "10.1.0.10", MasterPort: 41001}
	got, ps = spec.Resolve("burn", Values{Rank: rank}, nil)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	wantEnv = []EnvVar{{"NNODES", "3"}, {"NODE_RANK", "2"}, {"ADDR", "10.1.0.12"}, {"MASTER", "10.1.0.10:41001"}}
	if !reflect.DeepEqual(got.Environment, wantEnv) || !reflect.DeepEqual(got.Command, []string{"run", "3", "2", "10.1.0.10", "41001"}) {
		t.Fatalf("rank: env %v command %v", got.Environment, got.Command)
	}

	// Rank 0 of a run: NODE_RANK is 0, not unset.
	got, _ = spec.Resolve("burn", Values{Rank: &RankValues{NNodes: 2, NodeRank: 0, NodeAddr: "10.1.0.10", MasterAddr: "10.1.0.10", MasterPort: 41001}}, nil)
	if !reflect.DeepEqual(got.Command, []string{"run", "2", "0", "10.1.0.10", "41001"}) {
		t.Fatalf("rank 0 command %v", got.Command)
	}

	// A service that is not a multi-node job ignores the rank values.
	web, ps := spec.Resolve("web", Values{Rank: rank}, nil)
	if len(ps) > 0 || !reflect.DeepEqual(web.Environment, []EnvVar{{"PLAIN", "x"}}) {
		t.Fatalf("resident: %+v %v", web, ps)
	}
	single := mustParse(t, []byte(doc("", jobBlock{env: `{A: x}`, params: "-"}.yaml())))
	if r, ps := single.Resolve("burn", Values{Rank: rank}, nil); len(ps) > 0 || !reflect.DeepEqual(r.Environment, []EnvVar{{"A", "x"}}) {
		t.Fatalf("single-node job: %+v %v", r, ps)
	}
}

func TestRankVariableList(t *testing.T) {
	want := []string{"NNODES", "NODE_RANK", "NODE_ADDR", "MASTER_ADDR", "MASTER_PORT"}
	if !reflect.DeepEqual(RankVariables, want) {
		t.Fatalf("RankVariables = %v", RankVariables)
	}
	for _, name := range RankVariables {
		if strings.HasPrefix(name, PlatformPrefix) || isPlatformVariable(name) {
			t.Fatalf("%s overlaps the platform variables", name)
		}
	}
}
