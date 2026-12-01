package appspec

import (
	"strings"
	"testing"
)

const web = "x-gpuworks: {web: {}}"

func TestFileShapeProblems(t *testing.T) {
	valid := doc("", webService())
	runProblemCases(t, []problemCase{
		{"empty", "", []string{" " + CodeFileEmpty}},
		{"comment only", "# nothing\n", []string{" " + CodeFileEmpty}},
		{"two documents", valid + "---\n" + valid, []string{" " + CodeMultipleDocuments}},
		{"invalid yaml", "name: [\n", []string{" " + CodeYAMLInvalid}},
		{"not a mapping", "[1]\n", []string{" " + CodeWrongType}},
		{"anchor", doc("", webService("environment: &env {A: b}")), []string{"services.web.environment " + CodeAnchorUnsupported}},
		{"merge key", doc("", webService("environment: {<<: {A: b}}")), []string{"services.web.environment " + CodeKeyInvalid}},
		{"duplicate key", doc("", webService("image: other")), []string{"services.web.image " + CodeKeyDuplicate}},
	})
}

func TestTopLevelProblems(t *testing.T) {
	refused := []problemCase{}
	for _, key := range []string{"version", "volumes", "networks", "configs", "secrets", "include", "x-other"} {
		refused = append(refused, problemCase{"refuses " + key, doc("", webService()) + key + ": {}\n", []string{key + " " + CodeKeyUnsupported}})
	}
	runProblemCases(t, refused)
	valid := doc("", webService())
	runProblemCases(t, []problemCase{
		{"no name", strings.TrimPrefix(valid, "name: demo\n"), []string{"name " + CodeFieldRequired}},
		{"bad name", strings.Replace(valid, "name: demo", "name: Demo_App", 1), []string{"name " + CodeNameInvalid}},
		{"name too long", strings.Replace(valid, "name: demo", "name: "+strings.Repeat("a", 41), 1), []string{"name " + CodeNameInvalid}},
		{"no metadata", "name: demo\nservices:\n" + webService(), []string{"x-gpuworks " + CodeFieldRequired}},
		{"schema 1", strings.Replace(valid, "schema: 2", "schema: 1", 1), []string{"x-gpuworks.schema " + CodeSchemaUnsupported}},
		{"schema as text", strings.Replace(valid, "schema: 2", `schema: "2"`, 1), []string{"x-gpuworks.schema " + CodeSchemaUnsupported}},
		{"no schema", strings.Replace(valid, "  schema: 2\n", "", 1), []string{"x-gpuworks.schema " + CodeFieldRequired}},
		{"no title", strings.Replace(valid, "  title: {en: Demo, zh: 演示}\n", "", 1), []string{"x-gpuworks.title " + CodeFieldRequired}},
		{"no description", strings.Replace(valid, "  description: {en: A demo, zh: 演示应用}\n", "", 1), []string{"x-gpuworks.description " + CodeFieldRequired}},
		{"title without zh", strings.Replace(valid, "zh: 演示}", `zh: ""}`, 1), []string{"x-gpuworks.title " + CodeTextIncomplete}},
		{"title language", strings.Replace(valid, "zh: 演示}", "fr: Démo}", 1), []string{"x-gpuworks.title.fr " + CodeTextLanguage}},
		{"variable in title", strings.Replace(valid, "en: Demo,", `en: "${USER}",`, 1), []string{"x-gpuworks.title.en " + CodeVariableForbidden}},
		{"unknown metadata", doc("ports: 1", webService()), []string{"x-gpuworks.ports " + CodeExtensionKeyUnknown}},
		{"image source", doc(`image_sources: ["a b"]`, webService()), []string{"x-gpuworks.image_sources[0] " + CodeImageInvalid}},
		{"image sources not a list", doc("image_sources: a", webService()), []string{"x-gpuworks.image_sources " + CodeWrongType}},
		{"data prefer", doc("data: {prefer: cloud}", webService("volumes: [\"${GPUWORKS_APP_DATA:-./d}:/d\"]")), []string{"x-gpuworks.data.prefer " + CodeDataPrefer}},
		{"data without prefer", doc("data: {allow_local: true}", webService("volumes: [\"${GPUWORKS_APP_DATA:-./d}:/d\"]")), []string{"x-gpuworks.data.prefer " + CodeFieldRequired}},
		{"data field", doc("data: {prefer: shared, dirs: [x]}", webService("volumes: [\"${GPUWORKS_APP_DATA:-./d}:/d\"]")), []string{"x-gpuworks.data.dirs " + CodeExtensionKeyUnknown}},
		{"data allow_local", doc(`data: {prefer: shared, allow_local: "yes"}`, webService("volumes: [\"${GPUWORKS_APP_DATA:-./d}:/d\"]")), []string{"x-gpuworks.data.allow_local " + CodeWrongType}},
		{"data unused", doc("data: {prefer: shared}", webService()), []string{"x-gpuworks.data " + CodeDataUnused}},
		{"data missing", doc("", webService("volumes: [\"${GPUWORKS_APP_DATA:-./d}:/d\"]")), []string{"x-gpuworks.data " + CodeDataMissing}},
		{"no services", head, []string{"services " + CodeServicesMissing}},
		{"empty services", head + "services: {}\n", []string{"services " + CodeServicesMissing}},
		{"services not a mapping", head + "services: [a]\n", []string{"services " + CodeWrongType}},
	})
}

func TestServiceProblems(t *testing.T) {
	var cases []problemCase
	for _, key := range []string{"expose", "networks", "network_mode", "depends_on", "links", "healthcheck", "restart",
		"container_name", "env_file", "privileged", "extends", "labels", "stdin_open", "user"} {
		cases = append(cases, problemCase{"refuses " + key, doc("", webService(key+": x")), []string{"services.web." + key + " " + CodeKeyUnsupported}})
	}
	runProblemCases(t, cases)
	runProblemCases(t, []problemCase{
		{"service name", doc("", service("Web_1", "image: a")), []string{"services.Web_1 " + CodeServiceNameInvalid}},
		{"service not a mapping", doc("", "  web: a\n"), []string{"services.web " + CodeWrongType}},
		{"no image", doc("", service("web", "command: [x]")), []string{"services.web.image " + CodeFieldRequired}},
		{"image variable", doc("", service("web", "image: example/web:${TAG:-1}")), []string{"services.web.image " + CodeVariableForbidden}},
		{"image blank", doc("", service("web", `image: " "`)), []string{"services.web.image " + CodeImageInvalid}},
		{"second resident", doc("", webService(), service("db", "image: example/db:1")), []string{"services.db " + CodeResidentExtra}},
		{"profiles without job", doc("", webService(), service("tool", "image: a", "profiles: [job]")), []string{"services.tool.profiles " + CodeProfilesWithoutJob}},
		{"job without profiles", doc("", service("tool", "image: a", "x-gpuworks: {job: {title: {en: T, zh: T}}}")), []string{"services.tool.x-gpuworks.job " + CodeJobWithoutProfiles}},
		{"profiles not a list", doc("", strings.Replace(jobService(nil, nil), "profiles: [job]", "profiles: job", 1)), []string{"services.burn.profiles " + CodeWrongType}},
		{"profiles empty list", doc("", strings.Replace(jobService(nil, nil), "profiles: [job]", "profiles: []", 1)), []string{"services.burn.profiles " + CodeProfilesInvalid}},
		// ports exists only to publish the web port under plain compose.
		{"fixed port", doc("", webService(`ports: ["8080:8080"]`, web)), []string{"services.web.ports[0] " + CodePortsShape}},
		{"different defaults", doc("", webService(`ports: ["${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-9090}"]`, web)), []string{"services.web.ports[0] " + CodePortsShape}},
		{"other host", doc("", webService(`ports: ["0.0.0.0:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"]`, web)), []string{"services.web.ports[0] " + CodePortsShape}},
		{"port out of range", doc("", webService(`ports: ["${GPUWORKS_WEB_PORT:-70000}:${GPUWORKS_WEB_PORT:-70000}"]`, web)), []string{"services.web.ports[0] " + CodePortsShape}},
		{"two ports", doc("", webService(`ports: ["${GPUWORKS_WEB_PORT:-80}:${GPUWORKS_WEB_PORT:-80}", "${GPUWORKS_WEB_PORT:-80}:${GPUWORKS_WEB_PORT:-80}"]`, web)), []string{"services.web.ports " + CodePortsShape}},
		{"long port syntax", doc("", webService(`ports: [{target: 80}]`, web)), []string{"services.web.ports[0] " + CodeWrongType}},
		{"ports without web", doc("", webService(`ports: ["${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"]`)), []string{"services.web.ports " + CodePortsWithoutWeb}},
		{"ports on a job", doc("", jobService([]string{`ports: ["${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"]`}, nil)), []string{"services.burn.ports " + CodePortsNotResident}},
		{"port default differs from command", doc("", webService(`command: [serve, "${GPUWORKS_WEB_PORT:-9000}"]`, `ports: ["${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"]`, web)),
			[]string{"services.web.ports[0] " + CodePlatformDefaultDiffers}},
		{"default differs across services", doc("data: {prefer: shared}", webService(`volumes: ["${GPUWORKS_APP_DATA:-./a}:/a"]`),
			jobService([]string{`volumes: ["${GPUWORKS_APP_DATA:-./b}:/b"]`}, nil)), []string{"services.burn.volumes[0] " + CodePlatformDefaultDiffers}},
		// Resident services get no devices; jobs may carry device
		// reservations only.
		{"deploy on resident", doc("", webService("deploy: {resources: {reservations: {devices: [{capabilities: [gpu]}]}}}")), []string{"services.web.deploy " + CodeDevicesOnResident}},
		{"gpus on resident", doc("", webService("gpus: all")), []string{"services.web.gpus " + CodeDevicesOnResident}},
		{"devices on resident", doc("", webService(`devices: ["/dev/kfd"]`)), []string{"services.web.devices " + CodeDevicesOnResident}},
		{"runtime on resident", doc("", webService("runtime: nvidia")), []string{"services.web.runtime " + CodeDevicesOnResident}},
		{"deploy replicas", doc("", jobService([]string{"deploy: {replicas: 2, resources: {reservations: {devices: []}}}"}, nil)), []string{"services.burn.deploy.replicas " + CodeDeployUnsupported}},
		{"deploy limits", doc("", jobService([]string{"deploy: {resources: {limits: {cpus: '1'}, reservations: {devices: []}}}"}, nil)), []string{"services.burn.deploy.resources.limits " + CodeDeployUnsupported}},
		{"deploy reservation memory", doc("", jobService([]string{"deploy: {resources: {reservations: {memory: 1G, devices: []}}}"}, nil)), []string{"services.burn.deploy.resources.reservations.memory " + CodeDeployUnsupported}},
		{"deploy without devices", doc("", jobService([]string{"deploy: {resources: {reservations: {}}}"}, nil)), []string{"services.burn.deploy.resources.reservations.devices " + CodeFieldRequired}},
		{"deploy not a mapping", doc("", jobService([]string{"deploy: []"}, nil)), []string{"services.burn.deploy " + CodeWrongType}},
	})
}

func TestCapabilityProblems(t *testing.T) {
	views := func(items ...string) string { return "x-gpuworks: {web: {views: [" + strings.Join(items, ", ") + "]}}" }
	view := func(key, path string) string { return "{key: " + key + ", path: " + path + ", label: {en: A, zh: B}}" }
	runProblemCases(t, []problemCase{
		{"unknown capability", doc("", webService("x-gpuworks: {gpu: true}")), []string{"services.web.x-gpuworks.gpu " + CodeExtensionKeyUnknown}},
		{"web field", doc("", webService("x-gpuworks: {web: {port: 80}}")), []string{"services.web.x-gpuworks.web.port " + CodeExtensionKeyUnknown}},
		{"health path", doc("", webService("x-gpuworks: {web: {health_path: health}}")), []string{"services.web.x-gpuworks.web.health_path " + CodeHealthPath}},
		{"base_path not a bool", doc("", webService(`x-gpuworks: {web: {base_path: "yes"}}`)), []string{"services.web.x-gpuworks.web.base_path " + CodeWrongType}},
		{"gateway not a bool", doc("", webService(`x-gpuworks: {gateway: "true"}`)), []string{"services.web.x-gpuworks.gateway " + CodeWrongType}},
		{"sandbox", doc("", webService("x-gpuworks: {sandbox: podman}")), []string{"services.web.x-gpuworks.sandbox " + CodeSandboxUnsupported}},
		{"web on a job", doc("", jobService(nil, nil)+"      web: {}\n"), []string{"services.burn.x-gpuworks.web " + CodeResidentOnly}},
		{"sandbox on a job", doc("", jobService(nil, nil)+"      sandbox: docker\n"), []string{"services.burn.x-gpuworks.sandbox " + CodeResidentOnly}},
		{"one view", doc("", webService(views(view("a", "/a")))), []string{"services.web.x-gpuworks.web.views " + CodeViewsCount}},
		{"view key", doc("", webService(views(view("A", "/a"), view("b", "/b")))), []string{"services.web.x-gpuworks.web.views[0].key " + CodeViewKey}},
		{"view key twice", doc("", webService(views(view("a", "/a"), view("a", "/b")))), []string{"services.web.x-gpuworks.web.views[1].key " + CodeViewKeyDuplicate}},
		{"view path", doc("", webService(views(view("a", "/a/../b"), view("b", "/b")))), []string{"services.web.x-gpuworks.web.views[0].path " + CodeViewPath}},
		{"view without label", doc("", webService(views("{key: a, path: /a}", view("b", "/b")))), []string{"services.web.x-gpuworks.web.views[0].label " + CodeFieldRequired}},
		{"view field", doc("", webService(views("{key: a, path: /a, label: {en: A, zh: B}, icon: x}", view("b", "/b")))), []string{"services.web.x-gpuworks.web.views[0].icon " + CodeExtensionKeyUnknown}},
		{"labels for no volume", doc("", webService(`x-gpuworks: {volume_labels: {/data: {en: a, zh: b}}}`)), []string{`services.web.x-gpuworks.volume_labels["/data"] ` + CodeVolumeLabelTarget}},
		{"empty labels", doc("", webService(`x-gpuworks: {volume_labels: {}}`)), []string{"services.web.x-gpuworks.volume_labels " + CodeVolumeLabelsEmpty}},
		{"label language", doc("data: {prefer: shared}", webService(`volumes: ["${GPUWORKS_APP_DATA:-./d}:/data"]`, `x-gpuworks: {volume_labels: {/data: {en: a}}}`)),
			[]string{`services.web.x-gpuworks.volume_labels["/data"] ` + CodeTextIncomplete}},
	})
	for _, tc := range []struct{ path, want string }{
		{"/a", ""}, {"a", "must start with /"}, {"//host", "must not start with //"}, {`/a\b`, "backslash"},
		{"/a?b", "path only"}, {"/a%20", "% escapes"}, {"/a b", "whitespace"}, {"/" + strings.Repeat("a", 300), "longer than"},
		{"/./a", `"." segment`},
	} {
		if got := viewPathProblem(tc.path); (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("viewPathProblem(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestFieldProblems(t *testing.T) {
	gateway := "x-gpuworks: {gateway: true}"
	runProblemCases(t, []problemCase{
		// Command and entrypoint.
		{"empty command", doc("", webService("command: []")), []string{"services.web.command " + CodeCommandEmpty}},
		{"blank command", doc("", webService(`command: "  "`)), []string{"services.web.command " + CodeCommandEmpty}},
		{"unterminated quote", doc("", webService(`command: "run 'a b"`)), []string{"services.web.command " + CodeCommandQuote}},
		{"trailing backslash", doc("", webService(`command: 'run \'`)), []string{"services.web.command " + CodeCommandBackslash}},
		{"shell operator", doc("", webService(`command: "run | tee log"`)), []string{"services.web.command " + CodeCommandShellOperator}},
		{"command substitution", doc("", webService("entrypoint: \"run `date`\"")), []string{"services.web.entrypoint " + CodeCommandShellOperator}},
		{"command mapping", doc("", webService("command: {a: b}")), []string{"services.web.command " + CodeWrongType}},
		{"command item mapping", doc("", webService("command: [{a: b}]")), []string{"services.web.command[0] " + CodeWrongType}},
		// Environment.
		{"reserved env", doc("", webService(gateway, "environment: {OPENAI_API_KEY: x}")), []string{"services.web.environment.OPENAI_API_KEY " + CodeEnvReserved}},
		{"reserved env in a list", doc("", webService(`environment: ["DOCKER_HOST=unix:///x"]`)), []string{"services.web.environment[0] " + CodeEnvReserved}},
		{"env name", doc("", webService(`environment: {"1A": x}`)), []string{"services.web.environment.1A " + CodeEnvNameInvalid}},
		{"env without value in a list", doc("", webService("environment: [FOO]")), []string{"services.web.environment[0] " + CodeEnvValueMissing}},
		{"env without value in a map", doc("", webService("environment: {FOO: null}")), []string{"services.web.environment.FOO " + CodeEnvValueMissing}},
		{"env twice", doc("", webService(`environment: ["A=1", "A=2"]`)), []string{"services.web.environment[1] " + CodeEnvDuplicate}},
		{"env scalar", doc("", webService("environment: A=1")), []string{"services.web.environment " + CodeWrongType}},
		{"env value mapping", doc("", webService("environment: {A: {b: c}}")), []string{"services.web.environment.A " + CodeWrongType}},
	})
}

func TestVolumeProblems(t *testing.T) {
	vol := func(items ...string) string {
		return doc("data: {prefer: shared}", webService(`volumes: ["`+strings.Join(items, `", "`)+`"]`))
	}
	at := "services.web.volumes[0] "
	runProblemCases(t, []problemCase{
		{"host path", vol("/srv/data:/data"), []string{at + CodeVolumeSource}},
		{"relative host path", vol("./data:/data"), []string{at + CodeVolumeSource}},
		{"other variable", vol("${GPUWORKS_WEB_PORT:-1}:/data"), []string{at + CodeVolumeSource}},
		{"variable not first", vol("/x${GPUWORKS_APP_DATA:-./d}:/data"), []string{at + CodeVolumeSource}},
		{"glued suffix", vol("${GPUWORKS_APP_DATA:-./d}x:/data"), []string{at + CodeVolumeSource}},
		{"climbing out", vol("${GPUWORKS_APP_DATA:-./d}/../other:/data"), []string{at + CodeVolumeSource}},
		{"unclean", vol("${GPUWORKS_INSTANCE_DATA:-./d}/a//b:/data"), []string{at + CodeVolumeSource}},
		{"empty default", vol("${GPUWORKS_APP_DATA:-}:/data"), []string{at + CodeVolumeSource}},
		{"no default", vol("${GPUWORKS_APP_DATA}:/data"), []string{at + CodePlatformDefaultMissing}},
		{"no target", vol("${GPUWORKS_APP_DATA:-./d}"), []string{at + CodeVolumeSyntax}},
		{"too many parts", vol("${GPUWORKS_APP_DATA:-./d}:/data:ro:x"), []string{at + CodeVolumeSyntax}},
		{"relative target", vol("${GPUWORKS_APP_DATA:-./d}:data"), []string{at + CodeVolumeTarget}},
		{"root target", vol("${GPUWORKS_APP_DATA:-./d}:/"), []string{at + CodeVolumeTarget}},
		{"target variable", vol("${GPUWORKS_APP_DATA:-./d}:/data/${X}"), []string{at + CodeVariableForbidden}},
		{"rw mode", vol("${GPUWORKS_APP_DATA:-./d}:/data:rw"), []string{at + CodeVolumeMode}},
		{"twice", vol("${GPUWORKS_APP_DATA:-./d}:/data", "${GPUWORKS_INSTANCE_DATA:-./i}:/data"), []string{"services.web.volumes[1] " + CodeVolumeDuplicate}},
		{"long syntax", doc("data: {prefer: shared}", webService("volumes: [{type: bind, source: x, target: /x}]")), []string{at + CodeVolumeSyntax}},
	})
}
