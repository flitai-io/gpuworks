package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
)

const appIndexUsage = `  gpuworks app index build DIR --out OUT [--base INDEX] [--only APP,...] [--serial N] [--bundle FILE]
                          build the app index of every app below DIR into OUT
  gpuworks app index verify INDEX
                          check an index directory or bundle and every file it lists`

// appIndex runs `gpuworks app index ...`: 0 done, 1 the index or an app has
// a problem, 2 a usage error or a file that cannot be read or written.
func appIndex(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+appIndexUsage)
		return 2
	}
	switch args[0] {
	case "build":
		return appIndexBuild(args[1:], stdout, stderr)
	case "verify":
		return appIndexVerify(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprintln(stderr, "usage:\n"+appIndexUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown app index subcommand %q\nusage:\n%s\n", args[0], appIndexUsage)
		return 2
	}
}

// openIndex opens an index directory, or a bundle (a .tar or .tar.gz
// file), as files.
func openIndex(path string) (fs.FS, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return os.DirFS(path), nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return appindex.ReadBundle(f)
}

// parseInterspersed parses flags written before or after the positional
// arguments and returns those; ok false carries the exit code (0 for
// -help).
func parseInterspersed(fs *flag.FlagSet, args []string) (positional []string, code int, ok bool) {
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, 0, false
			}
			return nil, 2, false
		}
		if fs.NArg() == 0 {
			return positional, 0, true
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// indexProblem prints an index error and says whether it was one (exit 1)
// rather than an I/O error (exit 2).
func indexProblem(stderr io.Writer, cmd string, err error) int {
	var ie *appindex.Error
	if errors.As(err, &ie) {
		fmt.Fprintf(stderr, "gpuworks app index %s: %s: %s\n", cmd, ie.Code, ie.Message)
		return 1
	}
	fmt.Fprintf(stderr, "gpuworks app index %s: %v\n", cmd, err)
	return 2
}

func appIndexBuild(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("app index build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "directory to write index.json and the compose files into (required)")
	base := fs.String("base", "", "an index built before (directory or bundle) whose versions the new index keeps")
	only := fs.String("only", "", "comma-separated app names to include (default: every app)")
	serial := fs.Uint64("serial", 0, "the index's serial (default: the base's plus one, or 1)")
	bundle := fs.String("bundle", "", "also write the index as a bundle (.tar.gz) an administrator can upload")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage:\n"+appIndexUsage+`

Finds every directory below DIR holding a compose.yaml (one app each), checks
each file as gpuworks app lint does and requires its x-gpuworks.version, and
writes OUT/index.json with OUT/<app>/<version>/compose.yaml. An optional
release.json beside the compose file gives the version's changelog and release
date, and icon.svg or icon.png its icon. SOURCE_DATE_EPOCH, when set, stamps
generated_at (and a version without a release date) for reproducible output.`)
		fs.PrintDefaults()
	}
	positional, code, ok := parseInterspersed(fs, args)
	if !ok {
		return code
	}
	if len(positional) != 1 || *out == "" {
		fs.Usage()
		return 2
	}
	dir := positional[0]
	opt := appindex.BuildOptions{Known: accelerator.KnownVendors(), Serial: *serial}
	if epoch := os.Getenv("SOURCE_DATE_EPOCH"); epoch != "" {
		sec, err := strconv.ParseInt(epoch, 10, 64)
		if err != nil {
			fmt.Fprintln(stderr, "gpuworks app index build: SOURCE_DATE_EPOCH is not a number")
			return 2
		}
		opt.Now = time.Unix(sec, 0)
	}
	if *only != "" {
		opt.Only = strings.Split(*only, ",")
	}
	if *base != "" {
		files, err := openIndex(*base)
		if err != nil {
			return indexProblem(stderr, "build", err)
		}
		opt.Base = files
	}
	files, x, err := appindex.Build(dir, opt)
	if err != nil {
		return indexProblem(stderr, "build", err)
	}
	if err := appindex.WriteDir(*out, files); err != nil {
		return indexProblem(stderr, "build", err)
	}
	if *bundle != "" {
		f, err := os.Create(*bundle)
		if err != nil {
			return indexProblem(stderr, "build", err)
		}
		werr := appindex.WriteBundle(f, files)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return indexProblem(stderr, "build", werr)
		}
	}
	for _, a := range x.Apps {
		versions := make([]string, 0, len(a.Versions))
		for _, v := range a.Versions {
			versions = append(versions, v.Version)
		}
		fmt.Fprintf(stdout, "%s: %s\n", a.Name, strings.Join(versions, ", "))
	}
	fmt.Fprintf(stdout, "%s: serial %d, %d %s\n", *out, x.Serial, len(x.Apps), plural(len(x.Apps), "app", "apps"))
	return 0
}

func appIndexVerify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("app index verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage:\n"+appIndexUsage+`

Reads INDEX (a directory holding index.json, or a bundle) and checks the index,
every file it lists against its sha256, and every compose file against the app
format and what the index says of it. Exits 0 when it verifies, 1 when it does
not, 2 when INDEX cannot be read.`)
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
	files, err := openIndex(fs.Arg(0))
	if err != nil {
		return indexProblem(stderr, "verify", err)
	}
	x, err := appindex.ParseFiles(files, accelerator.KnownVendors())
	if err != nil {
		return indexProblem(stderr, "verify", err)
	}
	versions := 0
	for _, a := range x.Apps {
		versions += len(a.Versions)
	}
	fmt.Fprintf(stdout, "%s: index serial %d verifies (%d %s, %d %s)\n", fs.Arg(0), x.Serial,
		len(x.Apps), plural(len(x.Apps), "app", "apps"), versions, plural(versions, "version", "versions"))
	return 0
}
