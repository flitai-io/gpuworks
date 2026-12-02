package appspec

import (
	"strings"
	"testing"
)

// resultPageApp is an app whose job names result_page: page; pages is the
// resident service's web.pages, written after the job on purpose (the
// reference is checked once every service is read).
func resultPageApp(page, pages string) string {
	out := "name: lab\nx-gpuworks:\n  schema: 2\n  title: {en: Lab, zh: 实验}\n  description: {en: Lab, zh: 实验}\nservices:\n" +
		"  run:\n    image: example/lab:1\n    profiles: [job]\n    x-gpuworks:\n      job:\n        title: {en: Run, zh: 运行}\n        gpus: {min: 0}\n"
	if page != "" {
		out += "        result_page: " + page + "\n"
	}
	out += "  web:\n    image: example/lab:1\n    x-gpuworks:\n      web:\n        health_path: /healthz\n"
	if pages != "" {
		out += "        pages:\n" + pages
	}
	return out
}

const runPage = "          - key: run\n            path: /run\n            title: {en: Run, zh: 运行}\n" +
	"            params:\n              - {name: id, type: string, required: true}\n"

func TestJobResultPage(t *testing.T) {
	spec, problems := Parse([]byte(resultPageApp("run", runPage)))
	if len(problems) > 0 {
		t.Fatalf("problems: %+v", problems)
	}
	job, _ := spec.Service("run")
	if job.Job.ResultPage != "run" {
		t.Fatalf("result page = %q", job.Job.ResultPage)
	}
	page, _ := spec.Resident().Web.Page("run")
	if name, ok := page.RunParam(); !ok || name != "id" {
		t.Fatalf("run param = %q %v", name, ok)
	}
	// None named: nothing to check.
	if _, problems := Parse([]byte(resultPageApp("", ""))); len(problems) > 0 {
		t.Fatalf("problems without a result page: %+v", problems)
	}
	at := "services.run.x-gpuworks.job.result_page"
	for _, tc := range []struct {
		name, page, pages, code string
	}{
		{"unknown page", "other", runPage, CodeResultPageUnknown},
		{"no pages at all", "run", "", CodeResultPageUnknown},
		{"two params", "run", runPage + "              - {name: rank, type: int}\n", CodeResultPageParams},
		{"optional param", "run", strings.Replace(runPage, "required: true", "required: false", 1), CodeResultPageParams},
		{"int param", "run", strings.Replace(runPage, "type: string", "type: int", 1), CodeResultPageParams},
		{"no param", "run", "          - key: run\n            path: /run\n            title: {en: Run, zh: 运行}\n", CodeResultPageParams},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems := Parse([]byte(resultPageApp(tc.page, tc.pages)))
			if len(problems) != 1 || problems[0].Path != at || problems[0].Code != tc.code ||
				problems[0].Params["job"] != "run" || problems[0].Params["page"] != tc.page || problems[0].Line == 0 {
				t.Fatalf("problems = %+v", problems)
			}
		})
	}
	// Not a value.
	_, problems = Parse([]byte(strings.Replace(resultPageApp("run", runPage), "result_page: run", "result_page: [run]", 1)))
	if len(problems) != 1 || problems[0].Code != CodeWrongType {
		t.Fatalf("problems = %+v", problems)
	}
}
