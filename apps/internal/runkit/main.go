package runkit

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
)

// App is an app binary: the subcommand serve runs its viewer, the
// subcommand named Job runs its job once. Both take --data, the data
// directory (default /data, where the compose file binds it).
type App struct {
	Binary         string
	Job            string
	DefaultWebPort int
	// RunJob runs the job and returns its exit code.
	RunJob func(ctx context.Context, dataDir string, stdout io.Writer) int
	// Viewer builds the viewer's handler.
	Viewer func(dataDir, basePath string, logf func(string, ...any)) (http.Handler, error)
	// Lookup reads the environment; nil is os.LookupEnv.
	Lookup func(string) (string, bool)
}

// Main runs the subcommand in args and returns the process exit code.
// SIGTERM and SIGINT cancel the job or stop the viewer.
func (a App) Main(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "serve" && args[0] != a.Job) {
		fmt.Fprintf(stderr, "usage: %s serve|%s [--data DIR]\n", a.Binary, a.Job)
		return ExitError
	}
	fs := flag.NewFlagSet(a.Binary+" "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", "/data", "the app's data directory")
	if err := fs.Parse(args[1:]); err != nil {
		return ExitError
	}
	ctx, stop := SignalContext(context.Background())
	defer stop()
	if args[0] == a.Job {
		return a.RunJob(ctx, *data, stdout)
	}
	if err := a.serve(ctx, *data, stderr); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", a.Binary, err)
		return ExitError
	}
	return 0
}

func (a App) serve(ctx context.Context, dataDir string, stderr io.Writer) error {
	lookup := a.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	cfg, err := ReadWebConfig(lookup, a.DefaultWebPort)
	if err != nil {
		return err
	}
	logf := func(format string, args ...any) { fmt.Fprintf(stderr, format+"\n", args...) }
	h, err := a.Viewer(dataDir, cfg.BasePath, logf)
	if err != nil {
		return err
	}
	base, _ := NormalizeBasePath(cfg.BasePath)
	secret, _ := lookup(EnvIdentitySecret)
	h = SecurityHeaders(RequireIdentity(h, secret, "/healthz", base+"healthz"))
	logf("serving %s on %s under %s", dataDir, cfg.Addr(), cfg.BasePath)
	return Serve(ctx, cfg.Addr(), h)
}
