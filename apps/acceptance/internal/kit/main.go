package kit

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// AppName is the app's name in compose.yaml and the "app" of every record
// its jobs write.
const AppName = "acceptance"

// Job is one job subcommand of the binary.
type Job struct {
	// Name is the subcommand, the job's service name in compose.yaml and
	// the kind of the records it writes.
	Name string
	// Run runs the job once and returns its exit code.
	Run func(ctx context.Context, dataDir string, stdout io.Writer) int
}

// App is the binary: the subcommand serve runs its viewer, each job's
// subcommand runs that job once. All take --data, the data directory
// (default /data, where the compose file binds it); serve also takes
// --instance, the instance's own data directory (default /instance).
type App struct {
	Binary         string
	Jobs           []Job
	DefaultWebPort int
	// Viewer builds the resident's handler; ctx ends when it stops.
	Viewer func(ctx context.Context, dirs Dirs, basePath string, logf func(string, ...any)) (http.Handler, error)
	// Lookup reads the environment; nil is os.LookupEnv.
	Lookup func(string) (string, bool)
}

func (a App) job(name string) (Job, bool) {
	for _, j := range a.Jobs {
		if j.Name == name {
			return j, true
		}
	}
	return Job{}, false
}

func (a App) usage() string {
	names := []string{"serve"}
	for _, j := range a.Jobs {
		names = append(names, j.Name)
	}
	return fmt.Sprintf("usage: %s %s [--data DIR]\n", a.Binary, strings.Join(names, "|"))
}

// Dirs are the data directories as the container sees them.
type Dirs struct {
	Data     string
	Instance string
}

// Main runs the subcommand in args and returns the process exit code.
// SIGTERM and SIGINT cancel the job or stop the viewer.
func (a App) Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, a.usage())
		return ExitError
	}
	job, isJob := a.job(args[0])
	if !isJob && args[0] != "serve" {
		fmt.Fprint(stderr, a.usage())
		return ExitError
	}
	fs := flag.NewFlagSet(a.Binary+" "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", "/data", "the app's data directory")
	instance := "/instance"
	if !isJob {
		fs.StringVar(&instance, "instance", instance, "the instance's own data directory")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return ExitError
	}
	ctx, stop := SignalContext(context.Background())
	defer stop()
	if isJob {
		return job.Run(ctx, *data, stdout)
	}
	if err := a.serve(ctx, Dirs{Data: *data, Instance: instance}, stderr); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", a.Binary, err)
		return ExitError
	}
	return 0
}

func (a App) serve(ctx context.Context, dirs Dirs, stderr io.Writer) error {
	lookup := a.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	cfg, err := ReadWebConfig(lookup, a.DefaultWebPort)
	if err != nil {
		return err
	}
	logf := func(format string, args ...any) { fmt.Fprintf(stderr, format+"\n", args...) }
	h, err := a.Viewer(ctx, dirs, cfg.BasePath, logf)
	if err != nil {
		return err
	}
	base, _ := NormalizeBasePath(cfg.BasePath)
	secret, _ := lookup(runkit.EnvIdentitySecret)
	h = SecurityHeaders(runkit.RequireIdentity(h, secret, "/healthz", base+"healthz"))
	logf("serving %s on %s under %s", dirs.Data, cfg.Addr(), cfg.BasePath)
	return Serve(ctx, cfg.Addr(), h)
}
