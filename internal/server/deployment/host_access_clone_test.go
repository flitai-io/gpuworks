package deployment

import (
	"encoding/json"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestCheckClonedHostAccessEnforcesCustomTemplateCeiling(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetSecurityPolicy(store.SecurityPolicy{ContainerHostAccess: true}); err != nil {
		t.Fatal(err)
	}

	makeDep := func(source string, dockerArgs []string) *store.Deployment {
		raw, err := json.Marshal(deploy.CatalogSelection{
			SpecSource: source,
			SpecName:   "custom-priv",
			DockerArgs: dockerArgs,
		})
		if err != nil {
			t.Fatal(err)
		}
		return &store.Deployment{
			ID:                       42,
			TemplateSpecSource:       source,
			CatalogSelectionSnapshot: string(raw),
		}
	}

	customDep := makeDep("user", []string{"--privileged"})
	upstreamDep := makeDep("upstream", []string{"--ipc=host"})

	// With server.yaml allow_container_host_access=false, cloning a deployment
	// backed by a privileged custom template must be refused even if the stored
	// console switch was true.
	lockedSvc := New(Deps{Store: st, AllowContainerHostAccess: false})
	err = lockedSvc.CheckClonedHostAccess(store.DefaultTenantID, customDep)
	if err == nil || !strings.Contains(err.Error(), "allow_container_host_access") {
		t.Fatalf("clone of custom privileged template with ceiling=false = %v, want locked refusal", err)
	}
	if !containsProductCode(err, messages.ErrorDockerArgHostAccessRefused) {
		t.Fatalf("unexpected error code for custom template clone: %v", err)
	}

	// Built-in upstream templates remain exempt on clone.
	if err := lockedSvc.CheckClonedHostAccess(store.DefaultTenantID, upstreamDep); err != nil {
		t.Fatalf("clone of built-in upstream template must succeed, got %v", err)
	}

	// Once server.yaml allows container host access (and console switch is on),
	// cloning the custom template deployment succeeds.
	openSvc := New(Deps{Store: st, AllowContainerHostAccess: true})
	if err := openSvc.CheckClonedHostAccess(store.DefaultTenantID, customDep); err != nil {
		t.Fatalf("clone of custom privileged template with ceiling=true & switch=true = %v, want nil", err)
	}
}
