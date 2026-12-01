package appspec

import (
	"reflect"
	"strings"
	"testing"
)

func indent(s, prefix string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

// head is the valid top of an app named demo, up to its x-gpuworks fields.
const head = "name: demo\n" +
	"x-gpuworks:\n" +
	"  schema: 2\n" +
	"  title: {en: Demo, zh: 演示}\n" +
	"  description: {en: A demo, zh: 演示应用}\n"

// doc builds an app: meta lines go under the top-level x-gpuworks, then the
// services.
func doc(meta string, services ...string) string {
	return head + indent(meta, "  ") + "services:\n" + strings.Join(services, "")
}

// service is one service block with lines under it.
func service(name string, lines ...string) string {
	return "  " + name + ":\n" + indent(strings.Join(lines, "\n"), "    ")
}

// webService is the resident service "web" with lines added.
func webService(lines ...string) string {
	return service("web", append([]string{"image: example/web:1"}, lines...)...)
}

// jobService is the job "burn" taking parameter N (int, default 5) through
// its environment; svc lines go under the service, job lines under its
// x-gpuworks.job.
func jobService(svc, job []string) string {
	return jobBlock{svc: svc, job: job}.yaml()
}

// jobBlock is a job service with its environment and params replaceable ("-"
// leaves one out).
type jobBlock struct {
	name   string
	env    string
	params string
	svc    []string
	job    []string
}

func (j jobBlock) yaml() string {
	if j.name == "" {
		j.name = "burn"
	}
	if j.env == "" {
		j.env = `{N: "${N:-5}"}`
	}
	if j.params == "" {
		j.params = "[{name: N, type: int, default: 5}]"
	}
	lines := []string{"image: example/burn:1", "profiles: [job]"}
	if j.env != "-" {
		lines = append(lines, "environment: "+j.env)
	}
	lines = append(lines, j.svc...)
	jobLines := []string{"title: {en: Burn, zh: 烤机}"}
	if j.params != "-" {
		jobLines = append(jobLines, "params: "+j.params)
	}
	jobLines = append(jobLines, j.job...)
	lines = append(lines, "x-gpuworks:\n  job:\n"+indent(strings.Join(jobLines, "\n"), "    "))
	return service(j.name, lines...)
}

// keys lists problems as "path CODE".
func keys(ps []Problem) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Path+" "+p.Code)
	}
	return out
}

type problemCase struct {
	name string
	yaml string
	want []string // "path CODE", every problem in order
}

func runProblemCases(t *testing.T, cases []problemCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, problems := Parse([]byte(tc.yaml))
			if spec != nil {
				t.Fatalf("a file with problems returned a spec\n%s", tc.yaml)
			}
			if got := keys(problems); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("problems = %q\nwant       %q\nmessages: %v\n%s", got, tc.want, problems, tc.yaml)
			}
			for _, p := range problems {
				if p.Message == "" || p.Code == "" {
					t.Fatalf("problem without code or message: %+v", p)
				}
			}
		})
	}
}
