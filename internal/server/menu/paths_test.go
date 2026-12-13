package menu

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every console address the server hands out opens a page the console has
// (ConsolePages is kept equal to ui/src/App.tsx's routes by
// TestConsolePagesMatchTheConsoleRoutes), and builds the address it says.
func TestConsoleAddressesOpenAConsolePage(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{DeploymentPath(7), "/deployments?deployment=7"},
		{BenchmarkRunPath(3), "/evaluations/3"},
		{ModelPath(101), "/models?detail=101"},
		{DeployModelPath(101), "/deploy?model=101"},
		{JobRunPath("r1a2b3c4"), "/tasks/job-runs/r1a2b3c4"},
		{AppInstancePath("i1a2b3c4"), "/apps/instances/i1a2b3c4"},
		{AppOpenPath("notes", ""), "/apps/open/notes"},
		{AppOpenPath("notes", "run"), "/apps/open/notes/run"},
		{AppOpenPath("my notes", "run"), "/apps/open/my%20notes/run"},
	} {
		if c.got != c.want {
			t.Errorf("address %q, want %q", c.got, c.want)
		}
		if !KnownPath(c.got, nil) {
			t.Errorf("%q opens no console page", c.got)
		}
	}
}

// The server's console addresses come from paths.go alone: no other server
// file sets a console address field (console_path, deploy_path, result_url,
// open_url, a task's link) from a literal path, which is how a benchmark
// run once pointed at a page the console does not have.
func TestConsoleAddressesAreBuiltInOnePlace(t *testing.T) {
	literal := regexp.MustCompile(`\b(ConsolePath|DeployPath|ResultURL|OpenURL)\s*[:=]\s*"/`)
	var bad []string
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			if literal.MatchString(line) {
				bad = append(bad, p+":"+itoa(i+1)+": "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Fatalf("console addresses built from a literal path (use internal/server/menu/paths.go):\n%s", strings.Join(bad, "\n"))
	}
}
