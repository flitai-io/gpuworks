package apps

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// storedFailure is how a code is stored as a failure: on a job run or rank
// (job), on an instance (instance), on a workspace or its snapshot
// (workspace), and the parameters failureDTO gives a job run's failure of
// that code. An instance's failure has none; a workspace's those
// workspaceDTO gives (workspaceFailureParams).
type storedFailure struct {
	job, instance, workspace bool
	params                   []string
}

// workspaceFailureParams are the parameters workspaceDTO gives a
// workspace's stored failure (or stop reason) of a code; any other code
// has none.
var workspaceFailureParams = map[string][]string{
	proto.ErrorWorkspaceLifetime:         {"seconds"},
	proto.ErrorWorkspaceWaitTimeout:      {"seconds"},
	proto.ErrorWorkspaceSnapshotTooLarge: {"size_bytes", "max_bytes"},
}

// storedFailures is every code a job run, a rank or an instance is stored
// failed with. The agent's and the server's literal codes are found in the
// source (TestEveryStoredFailureCodeIsListed); a code a refusal carries
// into a run's end through codeOf is listed by hand, with where it comes
// from.
var storedFailures = map[string]storedFailure{
	// The agent's (internal/agent/apps): a job run's end, an instance's
	// report.
	proto.ErrorAppJobExited:             {job: true, params: []string{"exit_code"}},
	proto.ErrorAppJobOOMKilled:          {job: true, params: []string{"exit_code"}},
	proto.ErrorAppJobStart:              {job: true},
	proto.ErrorAppJobDevices:            {job: true},
	proto.ErrorAppJobContainerLost:      {job: true},
	proto.ErrorAppJobModelMount:         {job: true},
	proto.ErrorAppJobEndpoint:           {job: true},
	proto.ErrorAppImagePull:             {job: true, instance: true, workspace: true},
	proto.ErrorAppMount:                 {job: true, instance: true, workspace: true},
	proto.ErrorAppPrivilegedUnsupported: {job: true, instance: true},
	proto.ErrorAppRuntimeUnsupported:    {job: true, instance: true, workspace: true},
	proto.ErrorAppStart:                 {instance: true},
	proto.ErrorAppPortInUse:             {job: true, instance: true, workspace: true},
	// The causes a runtime names when it refuses a container (startFailure).
	proto.ErrorAppDiskFull:          {job: true, instance: true, workspace: true},
	proto.ErrorAppGPUDriverMismatch: {job: true, instance: true, workspace: true},
	proto.ErrorAppGPURuntimeMissing: {job: true, instance: true, workspace: true},
	proto.ErrorAppUnhealthy:         {instance: true},

	// The server's own ends of a run or rank.
	proto.ErrorAppJobNodeLost:         {job: true, params: []string{"node"}},
	proto.ErrorAppJobStartTimeout:     {job: true, params: []string{"minutes"}},
	proto.ErrorAppJobWaitTimeout:      {job: true, params: []string{"seconds"}},
	proto.ErrorAppJobContentChanged:   {job: true},
	messages.ErrorAppInstanceNotFound: {job: true}, // desiredRun; claimRequest (instanceNotFound)
	messages.ErrorAppNotInstalled:     {job: true}, // desiredRun

	// Refusals a run's end carries (codeOf): planning a run over several
	// nodes (planning.PlanRanks), rendering it (renderJobRun, unresolved),
	// claiming a waiting run's cards (claimRequest, checkJobAgents,
	// runModels). An instance that does not render (renderFailureCode)
	// fails with the render's refusal.
	messages.ErrorAppJobComputeGroup:    {job: true},
	messages.ErrorAppJobMultiNodeVendor: {job: true},
	messages.ErrorAppJobNotFound:        {job: true},
	messages.ErrorAppGrantMissing:       {job: true, instance: true},
	messages.ErrorAppSpecUnresolved:     {job: true, instance: true},
	messages.ErrorAppJobNodeIneligible:  {job: true},
	messages.ErrorAppJobModelNotFound:   {job: true},
	messages.ErrorAppJobModelNotPresent: {job: true},

	// A workspace's failures (and stop reasons) and its snapshot's: the
	// agent's (internal/agent/apps), the server's (failWorkspace,
	// StopAppWorkspace, SetAppWorkspaceState) and a forced node delete's
	// (store.LoseNodeAppWorkspaces).
	proto.ErrorWorkspaceContainerLost:              {workspace: true},
	proto.ErrorWorkspaceStart:                      {workspace: true},
	proto.ErrorWorkspaceDevices:                    {workspace: true},
	proto.ErrorWorkspaceExited:                     {workspace: true},
	proto.ErrorWorkspaceRebind:                     {workspace: true},
	proto.ErrorWorkspacePortsUnsupported:           {workspace: true},
	proto.ErrorWorkspaceModelUnavailable:           {workspace: true},
	proto.ErrorWorkspaceSnapshotUnsupported:        {workspace: true},
	proto.ErrorWorkspaceSnapshotTooLarge:           {workspace: true},
	proto.ErrorWorkspaceSnapshotExcludeUnsupported: {workspace: true},
	proto.ErrorWorkspaceSnapshotFailed:             {workspace: true},
	proto.ErrorWorkspaceNodeLost:                   {workspace: true},
	proto.ErrorWorkspaceWaitTimeout:                {workspace: true},
	proto.ErrorWorkspaceLifetime:                   {workspace: true},
	// The server's refusal of a start whose storage mount the app's grants
	// no longer allow (checkStartMounts), kept as the failure.
	messages.ErrorWorkspaceMountRevoked: {workspace: true},
}

// notFailures are codes the agent's apps code names that are never stored
// as a failure: answers of a log request.
var notFailures = []string{proto.ErrorAppJobLogsNone, proto.ErrorAppJobLogsUnavailable}

// constValues are the string constants of the Go files in dir, by name.
func constValues(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range parseDir(t, dir) {
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, name := range spec.Names {
				if i < len(spec.Values) {
					if lit, ok := spec.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						out[name.Name], _ = strconv.Unquote(lit.Value)
					}
				}
			}
			return true
		})
	}
	return out
}

func parseDir(t *testing.T, dir string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var out []*ast.File
	fset := token.NewFileSet()
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	return out
}

// TestEveryStoredFailureCodeIsListed: every code the agent's apps code
// names, and every literal code the server ends a run or rank, or fails an
// instance, with (or falls back to through codeOf), is in storedFailures,
// so a new one cannot reach the console without its texts checked.
func TestEveryStoredFailureCodeIsListed(t *testing.T) {
	values := constValues(t, filepath.Join("..", "..", "proto"))
	for k, v := range constValues(t, filepath.Join("..", "messages")) {
		values[k] = v
	}
	code := func(e ast.Expr) (string, bool) {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return "", false
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || (pkg.Name != "proto" && pkg.Name != "messages") ||
			(!strings.HasPrefix(sel.Sel.Name, "ErrorApp") && !strings.HasPrefix(sel.Sel.Name, "ErrorWorkspace")) {
			return "", false
		}
		v, ok := values[sel.Sel.Name]
		if !ok {
			t.Fatalf("%s.%s: no such constant", pkg.Name, sel.Sel.Name)
		}
		return v, true
	}
	found := map[string]string{}
	for _, f := range parseDir(t, filepath.Join("..", "..", "agent", "apps")) {
		ast.Inspect(f, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok {
				if c, ok := code(e); ok && !slices.Contains(notFailures, c) {
					found[c] = "internal/agent/apps"
				}
			}
			return true
		})
	}
	// The argument that is the code, by the called function's name.
	codeArg := map[string]int{"EndAppJobRun": 2, "EndAppJobRunRank": 3, "SetAppServerState": 2, "end": 0, "codeOf": 1,
		"failWorkspace": 2, "StopAppWorkspace": 1, "SetAppWorkspaceState": 2}
	var arg func(e ast.Expr) []string
	arg = func(e ast.Expr) []string {
		if c, ok := code(e); ok {
			return []string{c}
		}
		if call, ok := e.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "codeOf" && len(call.Args) == 2 {
				return arg(call.Args[1])
			}
		}
		return nil
	}
	for _, f := range parseDir(t, ".") {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var name string
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				name = fn.Name
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			}
			if i, ok := codeArg[name]; ok && i < len(call.Args) {
				for _, c := range arg(call.Args[i]) {
					found[c] = "internal/server/apps " + name
				}
			}
			return true
		})
	}
	if len(found) < 10 {
		t.Fatalf("found only %v: the scan no longer sees the producers", found)
	}
	var missing []string
	for c, where := range found {
		if _, ok := storedFailures[c]; !ok {
			missing = append(missing, c+" ("+where+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("stored failure codes not in storedFailures: %v", missing)
	}
}

var placeholderRE = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)`)

// TestStoredFailureTextsUseOnlyTheParamsTheyAreGiven: for every stored
// failure code, in English and Chinese, the console's text of a job run's
// failure (appJobs storedFailure.<code>, else common apiError.<code>) interpolates
// only the parameters failureDTO gives that code, and the text of an
// instance's failure (apps instanceFailure.<code>, else the job run's)
// none: a stored failure keeps no other.
func TestStoredFailureTextsUseOnlyTheParamsTheyAreGiven(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		dir := filepath.Join("..", "..", "..", "ui", "src", "i18n", "locales", lang)
		var common struct {
			APIError map[string]string `json:"apiError"`
		}
		var appJobs struct {
			StoredFailure map[string]string `json:"storedFailure"`
		}
		var apps struct {
			InstanceFailure map[string]string `json:"instanceFailure"`
		}
		readJSON(t, filepath.Join(dir, "common.json"), &common)
		readJSON(t, filepath.Join(dir, "appJobs.json"), &appJobs)
		readJSON(t, filepath.Join(dir, "apps.json"), &apps)
		for code, sf := range storedFailures {
			jobText, ok := appJobs.StoredFailure[code]
			if !ok {
				jobText, ok = common.APIError[code]
			}
			if !ok {
				t.Errorf("%s: %s has no text", lang, code)
				continue
			}
			if sf.job {
				for _, m := range placeholderRE.FindAllStringSubmatch(jobText, -1) {
					if !slices.Contains(sf.params, m[1]) {
						t.Errorf("%s: a job run's %s interpolates %s, which its stored failure does not carry (it has %v): %q", lang, code, m[1], sf.params, jobText)
					}
				}
			}
			if sf.workspace {
				for _, m := range placeholderRE.FindAllStringSubmatch(jobText, -1) {
					if !slices.Contains(workspaceFailureParams[code], m[1]) {
						t.Errorf("%s: a workspace's %s interpolates %s, which its stored failure does not carry (it has %v): %q",
							lang, code, m[1], workspaceFailureParams[code], jobText)
					}
				}
			}
			if sf.instance {
				text, ok := apps.InstanceFailure[code]
				if !ok {
					text = jobText
				}
				if m := placeholderRE.FindStringSubmatch(text); m != nil {
					t.Errorf("%s: an instance's %s interpolates %s; an instance's failure carries no parameters: %q", lang, code, m[1], text)
				}
			}
		}
		for code := range appJobs.StoredFailure {
			if _, ok := storedFailures[code]; !ok {
				t.Errorf("%s: storedFailure.%s is not a stored failure code", lang, code)
			}
		}
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
