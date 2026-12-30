package seed

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
)

// A template that needs another --ulimit or --security-opt has to run on
// Kubernetes too, where a pod states only some of them: before adding one
// here, check what the driver makes of it
// (internal/agent/runtime/kube/podspec_security.go).
func TestBuiltinSecurityOptionsHaveAPodEquivalent(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	var stated []string
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			args := strings.Fields(strings.Join(spec.DockerArgs, " "))
			for i, arg := range args {
				option, value, inline := strings.Cut(arg, "=")
				if option != "--ulimit" && option != "--security-opt" && option != "--privileged" {
					continue
				}
				if !inline && i+1 < len(args) {
					value = args[i+1]
				}
				if form := option + "=" + value; !slices.Contains(stated, form) {
					stated = append(stated, form)
				}
			}
		}
	}
	if want := []string{"--security-opt=seccomp=unconfined"}; !slices.Equal(stated, want) {
		t.Errorf("built-in templates state %q, want %q", stated, want)
	}
}

// TestBuiltinTemplatesHostAccessAllowlist pins the narrow set of host-access
// options that built-in upstream templates may ever declare.
//
// CRITICAL SECURITY RISK: Built-in upstream templates are exempt from
// server.yaml's default `allow_container_host_access: false` ceiling and can
// be deployed by any ordinary member with deployment permission. Introducing
// --privileged, --cap-add=SYS_ADMIN/ALL, --pid=host, --userns=host, --device,
// --use-api-socket, CDI annotations, host mounts, or device-switch env vars
// into a built-in template would ship a one-click host-root escape backdoor to
// every cluster running GPUWorks. Never relax this allowlist without explicit
// security review.
func TestBuiltinTemplatesHostAccessAllowlist(t *testing.T) {
	allowed := map[string]bool{
		"--cap-add=IPC_LOCK":                true,
		"--cap-add=SYS_NICE":                true,
		"--ipc=host":                        true,
		"--security-opt=seccomp=unconfined": true,
	}
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			items := append(deploy.DockerArgHostAccess(spec.DockerArgs), deploy.EnvHostAccess(spec.Env)...)
			for _, item := range items {
				if !allowed[item.Key()] {
					t.Errorf(
						"SECURITY RISK: built-in template %s/%s declares unapproved host-access item %q (key %q); "+
							"built-in upstream templates bypass server.yaml's allow_container_host_access: false ceiling "+
							"and can be deployed by non-admin members, so privileged or host-escape options are forbidden",
						model.ModelID, spec.Name, item.Arg+item.EnvKey, item.Key(),
					)
				}
			}
		}
	}
}
