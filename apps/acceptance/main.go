// Command acceptance-app is the hardware acceptance app: `serve` is its
// resident web service listing the runs of every job, and each further
// subcommand is one of its jobs, one acceptance check. `burn` loads every
// GPU visible to the container with gpu-burn and passes only if every one
// came through without a fault; `all-reduce` runs one nccl-tests collective
// over those GPUs, alone or as one rank of a run over several nodes. See
// README.md.
package main

import (
	"net/http"
	"os"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/allreduce"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/burn"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// app is the binary; its web port default is compose's
// ${GPUWORKS_WEB_PORT:-8080}. A further check is one more job here and its
// kind in newViewer.
var app = kit.App{
	Binary:         "acceptance-app",
	DefaultWebPort: 8080,
	Jobs: []kit.Job{
		{Name: burn.Job, Run: burn.Run},
		{Name: allreduce.Job, Run: allreduce.Run},
	},
	Viewer: func(dataDir, basePath string, logf func(string, ...any)) (http.Handler, error) {
		return newViewer(dataDir, basePath, logf).Handler()
	},
}

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}

func newViewer(dataDir, basePath string, logf func(string, ...any)) *kit.Viewer {
	return &kit.Viewer{
		Store: kit.Store{
			DataDir: dataDir,
			App:     kit.AppName,
			Kinds:   []*kit.Kind{burn.Kind(), allreduce.Kind()},
			Logf:    logf,
		},
		BasePath: basePath,
		Title:    kit.Text{EN: "Acceptance tests", ZH: "验收测试"},
	}
}
