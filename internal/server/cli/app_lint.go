package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appspec"
)

// appsUsageSection is the apps' and workspaces' part of the command usage.
const appsUsageSection = "apps:\n" + appUsage + "\n\nworkspaces:\n" + workspaceUsage + "\n"

const appUsage = `  gpuworks app lint DIR   check the app in DIR (its compose.yaml) against the app format
` + appIndexUsage

// appCommand runs `gpuworks app ...` and returns the exit code: 0 for a valid
// app, 1 when the file has problems, 2 for a usage error or a directory
// that cannot be read.
func appCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+appUsage)
		return 2
	}
	switch args[0] {
	case "lint":
		return appLint(args[1:], stdout, stderr)
	case "index":
		return appIndex(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprintln(stderr, "usage:\n"+appUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown app subcommand %q\nusage:\n%s\n", args[0], appUsage)
		return 2
	}
}

func appLint(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("app lint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage:\n"+appUsage+`

Reads DIR/compose.yaml (or compose.yml) and prints every problem with its
place in the file, its code and an explanation, then notes: the keys that
are accepted but ignored on the platform, and the jobs the platform runs on
the host network without network: host. Exits 0 when the app is valid, 1 when it
has problems, 2 when DIR cannot be read.`)
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	file, err := appspec.ComposePath(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, "gpuworks app lint:", err)
		return 2
	}
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintln(stderr, "gpuworks app lint:", err)
		return 2
	}
	spec, problems := appspec.Lint(data, accelerator.KnownVendors())
	if len(problems) > 0 {
		for _, p := range problems {
			where := file
			if p.Line > 0 {
				where = fmt.Sprintf("%s:%d:%d", file, p.Line, p.Column)
			}
			path := p.Path
			if path == "" {
				path = "(file)"
			}
			fmt.Fprintf(stdout, "%s: %s: %s: %s\n", where, path, p.Code, p.Message)
		}
		fmt.Fprintf(stdout, "%s: %d %s\n", file, len(problems), plural(len(problems), "problem", "problems"))
		return 1
	}
	var jobs []string
	for _, j := range spec.Jobs() {
		jobs = append(jobs, j.Name)
	}
	resident := "none"
	if r := spec.Resident(); r != nil {
		resident = r.Name
	}
	fmt.Fprintf(stdout, "%s: app %s is valid (resident service: %s; jobs: %s)\n", file, spec.Name, resident, listOrNone(jobs))
	if spec.Version != "" || spec.Requires.Platform != "" {
		fmt.Fprintf(stdout, "version: %s; requires platform: %s\n", orNone(spec.Version), orNone(spec.Requires.Platform))
	}
	for i, src := range spec.ImageSources {
		if spec.ServiceImageOf(src) == "" {
			fmt.Fprintf(stdout, "note: x-gpuworks.image_sources[%d]: %s names none of the services' images; "+
				"the platform uses it only for a workspace the app creates with the image it names\n", i, src)
		}
	}
	for i := range spec.Services {
		s := &spec.Services[i]
		for _, path := range s.IgnoredOnPlatform {
			fmt.Fprintf(stdout, "note: %s: accepted, ignored on the platform: %s\n", path, appspec.IgnoredReason(path))
		}
		if s.JobHostNetwork() && s.Job.Network != appspec.NetworkHost {
			fmt.Fprintf(stdout, "note: services.%s.x-gpuworks.job: runs on the host network on the platform: the job declares %s, "+
				"whose node-local endpoint (http://127.0.0.1:<port>) only the node's network reaches\n", s.Name, endpointUses(s))
		}
	}
	return 0
}

// endpointUses names what service s declares that the node-local endpoint
// serves: gateway, calls, platform.
func endpointUses(s *appspec.Service) string {
	var uses []string
	if s.Gateway {
		uses = append(uses, "gateway")
	}
	if s.Calls {
		uses = append(uses, "calls")
	}
	if len(s.Platform) > 0 {
		uses = append(uses, "platform")
	}
	return strings.Join(uses, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
