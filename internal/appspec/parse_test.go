package appspec

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name, ComposeFile))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustParse(t *testing.T, data []byte) *Spec {
	t.Helper()
	spec, problems := Parse(data)
	if len(problems) > 0 || spec == nil {
		t.Fatalf("problems: %v", problems)
	}
	return spec
}

func ptr[T any](v T) *T { return &v }

func TestFixturesParseWithoutProblems(t *testing.T) {
	for _, name := range []string{"gpu-burn", "evalscope", "job-only"} {
		t.Run(name, func(t *testing.T) {
			spec, problems, err := LoadDir(filepath.Join("testdata", name))
			if err != nil || len(problems) > 0 || spec == nil {
				t.Fatalf("err = %v, problems = %v", err, problems)
			}
		})
	}
}

func TestGPUBurnParsesToItsStructure(t *testing.T) {
	spec := mustParse(t, readFixture(t, "gpu-burn"))
	want := &Spec{
		Name:        "gpu-burn",
		Schema:      2,
		Title:       Text{EN: "GPU burn-in", ZH: "GPU 烤机"},
		Description: Text{EN: "Run gpu-burn on the assigned GPUs and browse the logs of past runs.", ZH: "在分配到的 GPU 上运行 gpu-burn，并浏览历次运行的日志。"},
		Data:        &Data{Prefer: DataPreferShared, AllowLocal: true},
		Services: []Service{
			{
				Name:              "web",
				Image:             "python:3.12-slim",
				Command:           []string{"python3", "-m", "http.server", "${GPUWORKS_WEB_PORT:-8080}", "--bind", "${GPUWORKS_WEB_HOST:-0.0.0.0}", "--directory", "/data"},
				Volumes:           []Volume{{Base: VarAppData, Default: "./data", Target: "/data", ReadOnly: true}},
				Web:               &Web{HealthPath: "/", BasePath: true},
				IgnoredOnPlatform: []string{"services.web.ports"},
			},
			{
				Name:        "burn",
				Image:       "oguzpastirmaci/gpu-burn:latest",
				Entrypoint:  []string{"sh", "-c", `./gpu_burn "$$DURATION" 2>&1 | tee "/data/burn-$$(date +%Y%m%d-%H%M%S).log"`},
				Environment: []EnvVar{{Name: "DURATION", Value: "${DURATION:-600}"}},
				Volumes:     []Volume{{Base: VarAppData, Default: "./data", Target: "/data"}},
				Job: &Job{
					Title:       Text{EN: "Burn in", ZH: "烤机"},
					Description: Text{EN: "Load every assigned GPU for DURATION seconds and write the log to the app's data directory.", ZH: "让分配到的每张 GPU 满载 DURATION 秒，日志写进应用的数据目录。"},
					GPUs:        GPURequest{Min: 1, Exclusive: true},
					Nodes:       NodeRange{Min: 1, Max: 1},
					Params: []Param{{
						Name: "DURATION", Type: ParamInt, Default: ptr("600"), Min: ptr(10.0),
						Title: Text{EN: "Duration (seconds)", ZH: "时长（秒）"},
					}},
				},
				IgnoredOnPlatform: []string{"services.burn.deploy"},
			},
		},
	}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("spec =\n%#v\nwant\n%#v", spec, want)
	}
	if r := spec.Resident(); r == nil || r.Name != "web" {
		t.Fatalf("resident = %+v", r)
	}
	if jobs := spec.Jobs(); len(jobs) != 1 || jobs[0].Name != "burn" {
		t.Fatalf("jobs = %+v", jobs)
	}
	if d := spec.Services[1].Job.Defaults(); !reflect.DeepEqual(d, map[string]string{"DURATION": "600"}) {
		t.Fatalf("defaults = %v", d)
	}
	if _, ok := spec.Service("nope"); ok {
		t.Fatal("found a service that is not there")
	}
}

func TestEvalScopeKeepsItsServiceIntact(t *testing.T) {
	spec := mustParse(t, readFixture(t, "evalscope"))
	if spec.Name != "evalscope" || len(spec.Services) != 1 || len(spec.Jobs()) != 0 {
		t.Fatalf("spec = %+v", spec)
	}
	s := spec.Resident()
	if s.Image != "gpuworks/evalscope:1.14.0-r6" || !s.Gateway || s.Sandbox != SandboxDocker || s.Web.HealthPath != "/health" {
		t.Fatalf("service = %+v", s)
	}
	if len(s.Environment) != 13 || s.Environment[0] != (EnvVar{Name: "EVALSCOPE_DEFAULT_API_URL", Value: "${GPUWORKS_GATEWAY_URL:-}"}) {
		t.Fatalf("environment = %+v", s.Environment)
	}
	wantViews := []WebView{
		{Key: "studio", Path: "/studio/", Label: Text{EN: "Eval Studio", ZH: "Eval Studio"}},
		{Key: "classic", Path: "/dashboard", Label: Text{EN: "Classic", ZH: "经典"}},
	}
	if !reflect.DeepEqual(s.Web.Views, wantViews) {
		t.Fatalf("views = %+v", s.Web.Views)
	}
	if len(s.Volumes) != 5 || s.Volumes[2].Base != VarInstanceData || s.Volumes[2].Sub != "outputs" ||
		s.Volumes[2].Label == nil || s.Volumes[2].Label.EN != "Evaluation outputs and reports" {
		t.Fatalf("volumes = %+v", s.Volumes)
	}
	if !reflect.DeepEqual(s.IgnoredOnPlatform, []string{"services.evalscope.ports"}) {
		t.Fatalf("ignored = %v", s.IgnoredOnPlatform)
	}
}

func TestJobOnlyAppHasNoResidentService(t *testing.T) {
	spec := mustParse(t, readFixture(t, "job-only"))
	if spec.Resident() != nil {
		t.Fatal("a job-only app has a resident service")
	}
	jobs := spec.Jobs()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %+v", jobs)
	}
	j := jobs[0].Job
	if j.GPUs != (GPURequest{Min: 0, Exclusive: true}) || j.Network != NetworkHost || len(j.Params) != 2 {
		t.Fatalf("job = %+v", j)
	}
	format, shuffle := j.Params[0], j.Params[1]
	if format.Type != ParamEnum || !format.Required || *format.Default != "jsonl" ||
		!reflect.DeepEqual(format.Options, []string{"jsonl", "parquet", "csv"}) {
		t.Fatalf("FORMAT = %+v", format)
	}
	if shuffle.Type != ParamBool || shuffle.Required || *shuffle.Default != "false" || shuffle.Description.ZH != "先打乱行顺序" {
		t.Fatalf("SHUFFLE = %+v", shuffle)
	}
	if len(jobs[0].IgnoredOnPlatform) != 0 {
		t.Fatalf("ignored = %v", jobs[0].IgnoredOnPlatform)
	}
}

// Every accepted-but-ignored key is listed, in document order, with the
// reason lint prints for it.
func TestIgnoredOnPlatformListsEveryAcceptedKey(t *testing.T) {
	spec := mustParse(t, []byte(doc("",
		webService(`ports: ["${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"]`, "build: .", "x-gpuworks: {web: {}}"),
		jobService([]string{"build: {context: .}", "gpus: all", "runtime: nvidia", `devices: ["/dev/nvidia0"]`,
			"deploy: {resources: {reservations: {devices: [{driver: nvidia, count: 1, capabilities: [gpu]}]}}}"}, nil))))
	if got, want := spec.Services[0].IgnoredOnPlatform, []string{"services.web.ports", "services.web.build"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("web ignored = %v, want %v", got, want)
	}
	want := []string{"services.burn.build", "services.burn.gpus", "services.burn.runtime", "services.burn.devices", "services.burn.deploy"}
	if got := spec.Services[1].IgnoredOnPlatform; !reflect.DeepEqual(got, want) {
		t.Fatalf("burn ignored = %v, want %v", got, want)
	}
	for path, want := range map[string]string{
		"services.web.ports": "host network", "services.web.build": "docker compose build", "services.burn.gpus": "scheduler",
	} {
		if !strings.Contains(IgnoredReason(path), want) {
			t.Fatalf("IgnoredReason(%s) = %q", path, IgnoredReason(path))
		}
	}
}

// A string command splits as compose splits it, and keeps $$ and variable
// defaults as templates.
func TestStringCommandSplitsLikeCompose(t *testing.T) {
	spec := mustParse(t, []byte(doc("", webService(
		`command: "serve --port ${GPUWORKS_WEB_PORT:-8080} 'a b' \"c d\" e\\ f cost=$$5"`,
		`entrypoint: /bin/run`,
		"x-gpuworks: {web: {}}"))))
	s := spec.Services[0]
	want := []string{"serve", "--port", "${GPUWORKS_WEB_PORT:-8080}", "a b", "c d", "e f", "cost=$$5"}
	if !reflect.DeepEqual(s.Command, want) || !reflect.DeepEqual(s.Entrypoint, []string{"/bin/run"}) {
		t.Fatalf("command = %q, entrypoint = %q", s.Command, s.Entrypoint)
	}
}

func TestLoadDirFindsTheComposeFile(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := LoadDir(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("missing directory: %v", err)
	}
	if _, _, err := LoadDir(dir); !errors.Is(err, ErrNoComposeFile) {
		t.Fatalf("empty directory: %v", err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadDir(file); !errors.Is(err, errNotDir) {
		t.Fatal("a file is not an app directory")
	}
	if err := os.WriteFile(filepath.Join(dir, ComposeFileAlt), readFixture(t, "job-only"), 0o644); err != nil {
		t.Fatal(err)
	}
	if spec, problems, err := LoadDir(dir); err != nil || len(problems) > 0 || spec.Name != "dataset-tools" {
		t.Fatalf("compose.yml: %v %v", err, problems)
	}
	if err := os.WriteFile(filepath.Join(dir, ComposeFile), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadDir(dir); !errors.Is(err, ErrTwoComposeFiles) {
		t.Fatalf("two files: %v", err)
	}
}

func TestProblemString(t *testing.T) {
	p := Problem{Path: "services.web", Code: CodeFieldRequired, Message: "m"}
	if p.String() != "services.web: APP_FIELD_REQUIRED: m" {
		t.Fatal(p.String())
	}
	if (Problem{Code: CodeFileEmpty, Message: "m"}).String() != "(file): APP_FILE_EMPTY: m" {
		t.Fatal("file-level problem")
	}
}
