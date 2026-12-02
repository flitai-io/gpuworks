// Command acceptance-app is the GPU node acceptance app: `serve` is its
// resident web service (the suites, which run many tests over many nodes
// through the platform API, and the records of every run), and each
// further subcommand is one of its jobs, one test: dcgm-diag, burn,
// nvbandwidth, nccl-single, nccl-multi, nccl-nic, storage-fio and cpu-mem.
// See README.md.
package main

import (
	"context"
	"net/http"
	"os"
	"strings"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/burn"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/dcgm"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/fio"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nccl"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvbw"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/stress"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suiteweb"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// app is the binary; its web port default is compose's
// ${GPUWORKS_WEB_PORT:-8080}. A further test is one more job here, its
// kind in kinds, its service in compose.yaml and its name in
// suite.TestOrder.
var app = kit.App{
	Binary:         "acceptance-app",
	DefaultWebPort: 8080,
	Jobs: []kit.Job{
		{Name: dcgm.Job, Run: dcgm.Run},
		{Name: burn.Job, Run: burn.Run},
		{Name: nvbw.Job, Run: nvbw.Run},
		{Name: nccl.Single.Job, Run: nccl.Single.Run},
		{Name: nccl.Multi.Job, Run: nccl.Multi.Run},
		{Name: nccl.NIC.Job, Run: nccl.NIC.Run},
		{Name: fio.Job, Run: fio.Run},
		{Name: stress.Job, Run: stress.Run},
	},
	Viewer: func(ctx context.Context, dirs kit.Dirs, basePath string, logf func(string, ...any)) (http.Handler, error) {
		return resident(ctx, dirs, basePath, os.LookupEnv, logf)
	},
}

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}

// kinds are how the viewer shows each job's records.
func kinds() []*kit.Kind {
	return []*kit.Kind{dcgm.Kind(), burn.Kind(), nvbw.Kind(), nccl.Single.Kind(), nccl.Multi.Kind(), nccl.NIC.Kind(), fio.Kind(), stress.Kind()}
}

func newViewer(dataDir, basePath string, logf func(string, ...any)) *kit.Viewer {
	return &kit.Viewer{
		Store: kit.Store{
			DataDir: dataDir,
			App:     kit.AppName,
			Kinds:   kinds(),
			Logf:    logf,
		},
		BasePath: basePath,
		Title:    kit.Text{EN: "Acceptance tests", ZH: "验收测试"},
		Nav: []kit.NavLink{
			{Path: "", Title: kit.Text{EN: "Suites", ZH: "套件"}},
			{Path: "runs", Title: kit.Text{EN: "Runs", ZH: "运行记录"}},
		},
	}
}

// resident is the resident service: the run records' viewer with the
// suite pages on the same mux. On the platform it starts the suite manager,
// which resumes the suites that had not finished.
func resident(ctx context.Context, dirs kit.Dirs, basePath string, lookup func(string) (string, bool), logf func(string, ...any)) (http.Handler, error) {
	v := newViewer(dirs.Data, basePath, logf)
	secret, _ := lookup(runkit.EnvIdentitySecret)
	base, err := kit.NormalizeBasePath(basePath)
	if err != nil {
		return nil, err
	}
	web := &suiteweb.Handler{Viewer: v, DataDir: dirs.Data, Secret: secret, ConsoleLinks: strings.HasPrefix(base, "/app/")}
	if client, ok := platformapi.FromEnv(lookup); ok {
		m := &suite.Manager{Store: suite.Store{Dir: dirs.Instance}, Platform: client, Logf: logf}
		if err := m.Start(ctx); err != nil {
			return nil, err
		}
		web.Manager, web.Platform = m, client
		web.Catalog = &suite.CatalogSource{Options: client.JobOptions}
	} else {
		logf("no platform API (%s is empty): suites are off; each test runs on its own", platformapi.EnvURL)
	}
	if _, err := suite.LoadPresets(dirs.Data); err != nil {
		logf("presets: %v", err)
	}
	v.Home = web.Home()
	var regErr error
	v.Routes = func(mux *http.ServeMux, base string) { regErr = web.Register(mux, base) }
	h, err := v.Handler()
	if err != nil {
		return nil, err
	}
	return h, regErr
}
