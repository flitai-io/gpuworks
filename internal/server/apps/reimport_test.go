package apps

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// plainApp is an app whose resident service serves a web interface; extra
// is added to its service's x-gpuworks, data puts its data on a storage.
func plainApp(extra string, data bool) string {
	out := "name: plain\nx-gpuworks:\n  schema: 2\n  title: {en: Plain, zh: 简单}\n  description: {en: Plain, zh: 简单}\n"
	if data {
		out += "  data: {prefer: shared}\n"
	}
	out += "services:\n  web:\n    image: example/plain:1\n"
	if data {
		out += "    volumes:\n      - ${GPUWORKS_INSTANCE_DATA:-./data}:/data\n"
	}
	out += "    x-gpuworks:\n      web: {}\n" + extra
	return out
}

func (r *rig) importFile(t *testing.T, compose string) (dto.AppImportResult, error) {
	t.Helper()
	res, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: compose, Grants: grantsFor(t, compose, true)})
	if len(problems) > 0 {
		t.Fatalf("problems: %+v", problems)
	}
	return res, err
}

// renders reports that the instance's desired state renders (no
// APP_SPEC_UNRESOLVED) and returns it.
func (r *rig) renders(t *testing.T, id string) proto.AppDesiredState {
	t.Helper()
	inst, err := r.st.AppInstanceByID(id)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.svc.desired(inst)
	if err != nil {
		t.Fatalf("instance %s does not render: %v", id, err)
	}
	return p.spec
}

// Declaring gateway access or calls on an app whose instances were created
// without them gives each instance the node-local endpoint port in the
// import's transaction, distinct per node, and lists it as recreated with
// what it was given; the instances then render. Removing them again needs
// nothing and keeps the ports.
func TestReimportGivesInstancesTheEndpointTheyLack(t *testing.T) {
	for _, extra := range []string{"      gateway: true\n", "      calls: true\n", "      gateway: true\n      calls: true\n"} {
		t.Run(strings.TrimSpace(strings.ReplaceAll(extra, "\n", " ")), func(t *testing.T) {
			r := newRig(t)
			r.connect(t, r.a, proto.CapApps)
			if _, err := r.importFile(t, plainApp("", false)); err != nil {
				t.Fatal(err)
			}
			one := r.create(t, dto.AppInstanceCreateRequest{App: "plain", NodeUUID: r.a.UUID})
			two := r.create(t, dto.AppInstanceCreateRequest{App: "plain", NodeUUID: r.a.UUID})
			if one.GatewayPort != 0 || two.GatewayPort != 0 {
				t.Fatalf("endpoint ports before = %d %d", one.GatewayPort, two.GatewayPort)
			}
			res, err := r.importFile(t, plainApp(extra, false))
			if err != nil {
				t.Fatal(err)
			}
			want := []dto.AppImportInstance{
				{ID: one.ID, Name: one.Name, Assigned: []string{"endpoint_port"}},
				{ID: two.ID, Name: two.Name, Assigned: []string{"endpoint_port"}},
			}
			if one.ID > two.ID {
				want[0], want[1] = want[1], want[0]
			}
			if res.Recreated != 2 || !equalImported(res.RecreatedInstances, want) {
				t.Fatalf("result = %+v", res)
			}
			a, b := r.renders(t, one.ID), r.renders(t, two.ID)
			if a.GatewayPort == 0 || b.GatewayPort == 0 || a.GatewayPort == b.GatewayPort ||
				a.GatewayPort == a.WebPort || a.GatewayPort == b.WebPort || b.GatewayPort == a.WebPort {
				t.Fatalf("ports: one web %d endpoint %d, two web %d endpoint %d", a.WebPort, a.GatewayPort, b.WebPort, b.GatewayPort)
			}
			got, _ := r.st.AppInstanceByID(one.ID)
			if got.Generation != 2 || got.WebPort != one.WebPort {
				t.Fatalf("instance after = %+v", got)
			}
			// A new instance takes neither port.
			three := r.create(t, dto.AppInstanceCreateRequest{App: "plain", NodeUUID: r.a.UUID})
			for _, port := range []int{three.WebPort, three.GatewayPort} {
				if port == a.GatewayPort || port == b.GatewayPort {
					t.Fatalf("a new instance got a port an import gave: %+v", three)
				}
			}

			// Back: the capability goes, the instances keep their ports
			// and still render; nothing is assigned.
			res, err = r.importFile(t, plainApp("", false))
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range res.RecreatedInstances {
				if len(item.Assigned) != 0 {
					t.Fatalf("removing the capability assigned %+v", item)
				}
			}
			if spec := r.renders(t, one.ID); spec.GatewayPort != 0 || spec.Env["OPENAI_API_KEY"] != "" {
				t.Fatalf("rendered without the capability: %+v", spec)
			}
			if got, _ := r.st.AppInstanceByID(one.ID); got.GatewayPort != a.GatewayPort {
				t.Fatalf("the endpoint port was dropped: %+v", got)
			}
		})
	}
}

func equalImported(got, want []dto.AppImportInstance) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].ID != want[i].ID || got[i].Name != want[i].Name || strings.Join(got[i].Assigned, ",") != strings.Join(want[i].Assigned, ",") {
			return false
		}
	}
	return true
}

// Declaring data on an app with instances that have no storage is refused:
// the platform cannot choose a storage. Nothing changes; the error lists
// each instance and what it lacks. With the instances recreated on a
// storage, the same file imports.
func TestReimportAddingDataRefusesInstancesWithoutAStorage(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	if _, err := r.importFile(t, plainApp("", false)); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "plain"})
	before, _ := r.st.AppByName("plain")
	_, err := r.importFile(t, plainApp("", true))
	var lack *instancesLack
	if !errors.As(err, &lack) || productCode(err) != messages.ErrorAppInstancesLackStorage {
		t.Fatalf("err = %v", err)
	}
	if len(lack.Instances) != 1 || lack.Instances[0].ID != inst.ID || lack.Instances[0].Name != "plain" ||
		strings.Join(lack.Instances[0].Lacks, ",") != "storage" {
		t.Fatalf("lacking = %+v", lack.Instances)
	}
	var product *messages.ProductError
	if !errors.As(err, &product) || product.Params()["instances"] != "plain" || product.Params()["count"] != 1 || product.Params()["app"] != "plain" {
		t.Fatalf("params = %+v", product)
	}
	after, _ := r.st.AppByName("plain")
	got, _ := r.st.AppInstanceByID(inst.ID)
	if after.Compose != before.Compose || got.Generation != 1 {
		t.Fatalf("a refused import changed something: generation %d", got.Generation)
	}
	r.renders(t, inst.ID)

	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.importFile(t, plainApp("", true)); err != nil {
		t.Fatalf("with no instance left: %v", err)
	}
	storage := r.sharedStorage(t, "team", r.a, true)
	withData := r.create(t, dto.AppInstanceCreateRequest{App: "plain", StorageID: storage})
	if spec := r.renders(t, withData.ID); len(spec.Mounts) != 1 {
		t.Fatalf("mounts = %+v", spec.Mounts)
	}

	// Back: dropping data keeps the instance and its storage; it renders
	// without mounts.
	if _, err := r.importFile(t, plainApp("", false)); err != nil {
		t.Fatal(err)
	}
	if spec := r.renders(t, withData.ID); len(spec.Mounts) != 0 {
		t.Fatalf("mounts after dropping data = %+v", spec.Mounts)
	}
	if got, _ := r.st.AppInstanceByID(withData.ID); got.StorageID != storage {
		t.Fatalf("storage = %d", got.StorageID)
	}
}

// Instances left without a port by an earlier replacement (the content is
// already the new one) get it from a re-import of the same file, which
// then recreates exactly them.
func TestUnchangedReimportRepairsInstancesWithoutTheirPorts(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	if _, err := r.importFile(t, plainApp("", false)); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "plain"})
	// The file replaced as before this check existed: no port given.
	if _, err := r.st.PutApp(approw.App{Name: "plain", Source: approw.SourceImported, Compose: plainApp("      gateway: true\n", false)}); err != nil {
		t.Fatal(err)
	}
	if got := mustInstance(t, r, inst.ID); got.GatewayPort != 0 {
		t.Fatalf("the plain replacement gave a port: %+v", got)
	}
	res, err := r.importFile(t, plainApp("      gateway: true\n", false))
	if err != nil {
		t.Fatal(err)
	}
	if res.Recreated != 1 || len(res.RecreatedInstances) != 1 || strings.Join(res.RecreatedInstances[0].Assigned, ",") != "endpoint_port" {
		t.Fatalf("result = %+v", res)
	}
	if spec := r.renders(t, inst.ID); spec.GatewayPort == 0 {
		t.Fatalf("no endpoint port: %+v", spec)
	}
}

func mustInstance(t *testing.T, r *rig, id string) approw.Instance {
	t.Helper()
	inst, err := r.st.AppInstanceByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

// An app with only jobs that gains a resident service with a web interface
// gives its jobs-only instances a web port; they leave jobs_only.
func TestReimportGivesAJobsOnlyInstanceItsWebPort(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	jobs := "name: plain\nx-gpuworks:\n  schema: 2\n  title: {en: Plain, zh: 简单}\n  description: {en: Plain, zh: 简单}\nservices:\n" +
		"  run:\n    image: example/plain:1\n    profiles: [job]\n    x-gpuworks:\n      job:\n        title: {en: Run, zh: 运行}\n        gpus: {min: 0}\n"
	if _, err := r.importFile(t, jobs); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "plain"})
	if inst.State != approw.StateJobsOnly || inst.WebPort != 0 {
		t.Fatalf("jobs-only instance = %+v", inst)
	}
	withWeb := strings.Replace(jobs, "services:\n", "services:\n  web:\n    image: example/plain:1\n    x-gpuworks:\n      web: {}\n", 1)
	res, err := r.importFile(t, withWeb)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RecreatedInstances) != 1 || strings.Join(res.RecreatedInstances[0].Assigned, ",") != "web_port" {
		t.Fatalf("result = %+v", res)
	}
	got := mustInstance(t, r, inst.ID)
	if got.WebPort == 0 || got.State != approw.StatePending {
		t.Fatalf("instance = %+v", got)
	}
	r.renders(t, inst.ID)
}

// A builtin's new version goes through the same check: its instances get
// the endpoint port it now needs.
func TestSeedBuiltinGivesInstancesTheirPorts(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	seed := func(extra string) fstest.MapFS {
		return fstest.MapFS{"plain/compose.yaml": {Data: []byte(plainApp(extra, false))}}
	}
	if err := r.svc.SeedBuiltin(t.Context(), seed("")); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "plain"})
	if err := r.svc.SeedBuiltin(t.Context(), seed("      gateway: true\n")); err != nil {
		t.Fatal(err)
	}
	if spec := r.renders(t, inst.ID); spec.GatewayPort == 0 {
		t.Fatalf("no endpoint port: %+v", spec)
	}
	// A version that keeps data is skipped: the instance has no storage.
	err := r.svc.SeedBuiltin(t.Context(), fstest.MapFS{"plain/compose.yaml": {Data: []byte(plainApp("", true))}})
	if err == nil || !strings.Contains(err.Error(), "plain") {
		t.Fatalf("seed error = %v", err)
	}
	if got, _ := r.st.AppByName("plain"); strings.Contains(got.Compose, "data:") {
		t.Fatal("the version the instances cannot run was installed")
	}
}
