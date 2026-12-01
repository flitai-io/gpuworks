package appspec

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestShmSizeParses(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
	}{
		{"1073741824", 1 << 30},
		{"1g", 1 << 30},
		{"1G", 1 << 30},
		{"1GB", 1 << 30},
		{"512m", 512 << 20},
		{"512Mb", 512 << 20},
		{"64gb", MaxShmBytes},
		{"64g", MaxShmBytes},
		{"2048k", 2 << 20},
		{"4096kb", 4 << 20},
		{"100b", 100},
		{"1", 1},
		{`"2g"`, 2 << 30},
	} {
		t.Run(tc.value, func(t *testing.T) {
			spec := mustParse(t, []byte(doc("", webService("shm_size: "+tc.value))))
			if got := spec.Services[0].ShmBytes; got != tc.want {
				t.Fatalf("ShmBytes = %d, want %d", got, tc.want)
			}
		})
	}
	// An integer written as YAML reads the same as one in quotes.
	spec := mustParse(t, []byte(doc("", webService("shm_size: 67108864"))))
	if spec.Services[0].ShmBytes != 64<<20 {
		t.Fatalf("integer shm_size = %d", spec.Services[0].ShmBytes)
	}
	// Absent: the runtime's default.
	if mustParse(t, []byte(doc("", webService()))).Services[0].ShmBytes != 0 {
		t.Fatal("ShmBytes without shm_size")
	}
}

func TestShmSizeProblems(t *testing.T) {
	at := "services.web.shm_size "
	web := func(v string) string { return doc("", webService("shm_size: "+v)) }
	runProblemCases(t, []problemCase{
		{"zero", web(`"0"`), []string{at + CodeShmSizeRange}},
		{"zero with a unit", web("0g"), []string{at + CodeShmSizeRange}},
		{"above the limit", web("65g"), []string{at + CodeShmSizeRange}},
		{"above the limit in bytes", web("68719476737"), []string{at + CodeShmSizeRange}},
		{"too large for a number", web("99999999999999999999g"), []string{at + CodeShmSizeRange}},
		{"fraction", web("1.5g"), []string{at + CodeShmSizeInvalid}},
		{"text", web("abc"), []string{at + CodeShmSizeInvalid}},
		{"unknown unit", web("1t"), []string{at + CodeShmSizeInvalid}},
		{"unit without a number", web("g"), []string{at + CodeShmSizeInvalid}},
		{"blank before the unit", web(`"1 g"`), []string{at + CodeShmSizeInvalid}},
		{"negative", web("-1g"), []string{at + CodeShmSizeInvalid}},
		{"variable", web(`"${SHM:-1g}"`), []string{at + CodeVariableForbidden}},
		{"on a job", doc("", jobService([]string{"shm_size: 65g"}, nil)), []string{"services.burn.shm_size " + CodeShmSizeRange}},
		{"a mapping", web("{size: 1g}"), []string{at + CodeWrongType}},
		{"ipc", doc("", webService("ipc: host")), []string{"services.web.ipc " + CodeKeyUnsupported}},
	})
	_, ps := Parse([]byte(web("65g")))
	if len(ps) != 1 || !reflect.DeepEqual(ps[0].Params, map[string]string{"value": "65g", "max": "64g"}) {
		t.Fatalf("range problem = %v", ps)
	}
	if strconv.FormatInt(MaxShmBytes, 10) != "68719476736" {
		t.Fatal("MaxShmBytes is 64 GiB")
	}
}

func TestIPCIsRefusedWithAnExplanation(t *testing.T) {
	_, ps := Parse([]byte(doc("", jobService([]string{"ipc: host"}, nil))))
	if len(ps) != 1 || ps[0].Code != CodeKeyUnsupported || ps[0].Params["key"] != "ipc" {
		t.Fatalf("problems = %v", ps)
	}
	for _, want := range []string{"shm_size", "/dev/shm", "IPC namespace"} {
		if !strings.Contains(ps[0].Message, want) {
			t.Fatalf("message %q does not mention %q", ps[0].Message, want)
		}
	}
}

func TestResolveCarriesShmSize(t *testing.T) {
	for _, svc := range []string{
		webService("shm_size: 1g"),
		jobBlock{env: "-", params: "-", svc: []string{"shm_size: 1g"}}.yaml(),
	} {
		spec := mustParse(t, []byte(doc("", svc)))
		name := spec.Services[0].Name
		got, ps := spec.Resolve(name, Values{}, nil)
		if len(ps) > 0 || got.ShmBytes != 1<<30 {
			t.Fatalf("%s: ShmBytes = %d %v", name, got.ShmBytes, ps)
		}
	}
	spec := mustParse(t, []byte(doc("", webService())))
	if got, _ := spec.Resolve("web", Values{}, nil); got.ShmBytes != 0 {
		t.Fatalf("no shm_size: ShmBytes = %d", got.ShmBytes)
	}
}
