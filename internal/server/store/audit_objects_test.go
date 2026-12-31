package store

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
)

// Each constructor names its object by a stable id, and the event goes to the
// tenant the object belongs to, whoever the caller is.
func TestAuditObjectsAreFiledWhereTheyBelong(t *testing.T) {
	const caller = TenantID(7)
	model := &Model{ID: 3, Name: "qwen"}
	for _, c := range []struct {
		obj            AuditObject
		kind, id, name string
		tenant         TenantID
	}{
		{AuditObject{}, "", "", "", caller},
		{UserAuditObject(&User{ID: 4, Username: "ann", TenantID: 2}), "user", "4", "ann", 2},
		{PlatformTokenAuditObject(&PlatformToken{ID: 5, Name: "ci", TenantID: 2}), "platform_token", "5", "ci", 2},
		{APIKeyAuditObject(&APIKey{ID: 6, Prefix: "gw-abc", Name: "app", TenantID: 2}), "api_key", "gw-abc", "app", 2},
		{DeploymentAuditObject(&Deployment{ID: 8, Name: "chat", TenantID: 2}), "deployment", "8", "chat", 2},
		{InstanceAuditObject(&Instance{UUID: "i-1", TenantID: 2}), "instance", "i-1", "", 2},
		{BatchAuditObject(&Batch{ID: "batch_0123456789abcdef01234567", TenantID: 2}), "batch", "batch_0123456789abcdef01234567", "", 2},
		{BatchFileAuditObject(&BatchFile{ID: "file-0123456789abcdef01234567", Filename: "in.jsonl", TenantID: 2}), "batch_file", "file-0123456789abcdef01234567", "in.jsonl", 2},
		{BenchmarkRunAuditObject(&BenchmarkRun{ID: 9, Name: "run-1", TenantID: 2}), "benchmark", "9", "run-1", 2},
		{NodeAuditObject(&Node{UUID: "n-1", Name: "rack-1", Hostname: "host-a"}), "node", "n-1", "rack-1", DefaultTenantID},
		{NodeAuditObject(&Node{UUID: "n-1", Hostname: "host-a"}), "node", "n-1", "host-a", DefaultTenantID},
		{ModelAuditObject(model), "model", "3", "qwen", DefaultTenantID},
		{RegisteredModelAuditObject(model), "model", "3", "qwen", caller},
		{ImageAuditObject(&Image{ID: 12, Name: "v0.10", ImageRef: "vllm/vllm-openai:v0.10"}), "image", "12", "vllm/vllm-openai:v0.10", DefaultTenantID},
		{ImageSeriesAuditObject(&ImageSeries{ID: 13, Name: "vllm-cuda"}), "image_series", "13", "vllm-cuda", DefaultTenantID},
		{InferenceTemplateAuditObject(&InferenceModel{ID: 14, ModelID: "qwen/qwen3-8b"}), "inference_template", "14", "qwen/qwen3-8b", DefaultTenantID},
		{PrivateInferenceTemplateAuditObject(&InferenceModel{ID: 15, ModelID: "qwen/qwen3-8b-copy"}), "inference_template", "15", "qwen/qwen3-8b-copy", caller},
		{CommunityCopyAuditObject(&CommunityCopy{CopyID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", PlanID: "plan-1"}), "community_copy", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "plan-1", DefaultTenantID},
		{CommunityStageAuditObject(2, "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "plan-1"), "community_stage", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "plan-1", 2},
		{SettingAuditObject("auth_policy"), "setting", "auth_policy", "auth_policy", DefaultTenantID},
		{PriorityClassAuditObject("gold"), "priority_class", "gold", "gold", DefaultTenantID},
		{TenantAuditObject(&Tenant{ID: 2, Slug: "acme"}), "tenant", "2", "acme", DefaultTenantID},
		{TerminalSessionAuditObject(&TerminalSession{ID: 9, NodeUUID: "n-1"}), "terminal_session", "9", "n-1", DefaultTenantID},
		{AgentUpgradeAuditObject(&AgentUpgradeRun{ID: 11, TargetVersion: "v26.12.0"}), "agent_upgrade", "11", "v26.12.0", DefaultTenantID},
		{DebugSessionAuditObject("20261225-000000-abcdef01"), "debug_session", "20261225-000000-abcdef01", "20261225-000000-abcdef01", DefaultTenantID},
		{DiagnosticsBundleAuditObject("20261225-000000-12345678"), "diagnostics_bundle", "20261225-000000-12345678", "20261225-000000-12345678", DefaultTenantID},
		{KubeClusterAuditObject(&KubeCluster{UUID: "k-1", Name: "prod-k8s"}), "kube_cluster", "k-1", "prod-k8s", DefaultTenantID},
		{SlurmClusterAuditObject(&SlurmCluster{UUID: "s-1", Name: "prod-slurm"}), "slurm_cluster", "s-1", "prod-slurm", DefaultTenantID},
		{NetworkAuditObject(&Network{ID: 9, Name: "rdma-a"}), "network", "9", "rdma-a", DefaultTenantID},
		{ManagementNetworkAuditObject(), "network", "0", "management", DefaultTenantID},
		{ProviderAuditObject(&Provider{ID: 10, Name: "cloud-a", CredsCipher: "secret"}), "provider", "10", "cloud-a", DefaultTenantID},
		{PullCredentialAuditObject(&SourceCredential{ID: 11, Host: "ghcr.io", Username: "bot", SecretCipher: "secret"}), "pull_credential", "11", "ghcr.io", DefaultTenantID},
		{PullProxyAuditObject(&PullProxy{ID: 12, HTTPProxy: "http://user:pass@proxy.corp:3128", Username: "u", SecretCipher: "secret", Note: "note"}), "pull_proxy", "12", "http://proxy.corp:3128", DefaultTenantID},
		{PullSourceRuleAuditObject(&PullSourceRule{ID: 13, Match: "docker.io/*", Note: "note"}), "pull_source_rule", "13", "docker.io/*", DefaultTenantID},
		{SyncGroupAuditObject(&SyncGroup{ID: 14, Name: "rack-a"}), "sync_group", "14", "rack-a", DefaultTenantID},
		{StorageAuditObject(&Storage{ID: 15, Name: "shared-nfs", MountOptions: "nfsvers=4"}), "storage", "15", "shared-nfs", DefaultTenantID},
		{AIConfigAuditObject(&AIConfig{ID: 7, Name: "deepseek", APIKey: "secret"}), "ai_config", "7", "deepseek", DefaultTenantID},
		{PlatformSSHKeyAuditObject(PlatformSSHKey{ID: 1, Fingerprint: "SHA256:abc", PrivateKeyCipher: "secret"}), "platform_ssh_key", "1", "SHA256:abc", DefaultTenantID},
		{PluginAuditObject("acme.ext"), "plugin", "acme.ext", "acme.ext", DefaultTenantID},
		{PluginOverrideAuditObject(12, "acme.ext"), "plugin_override", "12", "acme.ext", DefaultTenantID},
		{ClusterInvitationAuditObject("hash-1"), "cluster_invitation", ClusterInvitationRef("hash-1"), ClusterInvitationRef("hash-1"), DefaultTenantID},
		{ClusterMemberAuditObject("fp-1", "10.0.0.1:9443"), "cluster_member", "fp-1", "10.0.0.1:9443", DefaultTenantID},
		{ClusterAuditObject("cluster-1"), "cluster", "cluster-1", "cluster-1", DefaultTenantID},
	} {
		tenant, err := c.obj.filedIn(caller)
		if err != nil || tenant != c.tenant || c.obj.kind != c.kind || c.obj.id != c.id || c.obj.name != c.name {
			t.Errorf("%+v is filed in %d (%v), want %s %s %q in %d", c.obj, tenant, err, c.kind, c.id, c.name, c.tenant)
		}
	}
}

// An event that would go to no tenant, or to the wrong one, fails the write.
func TestAnAuditMistakeFailsTheWrite(t *testing.T) {
	nobody, robot := testAudit(), SystemAudit("robot", "tests.write")
	nobody.Tenant = 0
	for name, c := range map[string]struct {
		a   Audit
		obj AuditObject
	}{
		"a tenant object without a tenant":     {testAudit(), UserAuditObject(&User{ID: 4})},
		"a platform object with a tenant":      {testAudit(), AuditObject{kind: auditObjectNode, id: "n-1", tenant: 2}},
		"an unknown kind":                      {testAudit(), AuditObject{kind: "gadget", id: "1"}},
		"an object without a kind":             {testAudit(), AuditObject{id: "1"}},
		"a row that has no id yet":             {testAudit(), ModelAuditObject(&Model{Name: "qwen"})},
		"no object and no tenant":              {nobody, AuditObject{}},
		"a registered model without a tenant":  {nobody, RegisteredModelAuditObject(&Model{ID: 3})},
		"a system source outside the set":      {robot, PriorityClassAuditObject("high")},
		"nobody":                               {Audit{}, PriorityClassAuditObject("high")},
		"an action only the storage may write": {SystemAudit(AuditSourceRetention, auditlog.ActionTrim), PriorityClassAuditObject("high")},
	} {
		for _, k := range everyAuditStore(t) {
			err := k.s.auditedTx(t.Context(), c.a, txOn(k.s.db), func(tx *gorm.DB, rec *auditTx) error {
				return errors.Join(setClassText(tx, "changed"), rec.ok(c.obj))
			})
			if !errors.Is(err, auditlog.ErrInvalidEvent) || classNames(t, k.s)["high"] != "" || len(k.events()) != 0 {
				t.Errorf("%s, %s: %v, text %q, events %+v", name, k.name, err, classNames(t, k.s)["high"], k.events())
			}
		}
	}
}

// Every source SystemAudit names is one the store accepts, without a user.
func TestSystemAuditSources(t *testing.T) {
	s := newAuditStore(t)
	for i, source := range auditSources {
		if err := s.AppendAudit(t.Context(), SystemAudit(source, "tests.run"), SettingAuditObject("k"), AuditResultOK, ""); err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		if e := wantOneChain(t, s, i+1)[i].event(); e.ActorKind != auditlog.ActorSystem || e.ActorName != source || e.ActorUserID != 0 || e.TenantID != 1 {
			t.Errorf("%s left %+v", source, e)
		}
	}
}

// auditObjectEntities are the entities behind the object kinds. An audit event
// is the one whose kind differs from its entity: what is done to the record is
// the platform's.
var auditObjectEntities = map[string]string{
	auditObjectComputeContainer: "ComputeContainer", auditObjectVolume: "ComputeContainerVolume", auditObjectSavedImage: "ComputeContainerImage", auditObjectSSHKey: "UserSSHKey",
	auditObjectSharedDir: "ComputeContainerSharedDir",
	auditObjectUser:      "User", auditObjectPlatformToken: "PlatformToken", auditObjectAPIKey: "APIKey", auditObjectDeployment: "Deployment",
	auditObjectInstance: "Instance", auditObjectBatch: "Batch", auditObjectBatchFile: "BatchFile", auditObjectBenchmark: "BenchmarkRun",
	auditObjectNode: "Node", auditObjectModel: "Model", auditObjectImage: "Image", auditObjectImageSeries: "ImageSeries",
	auditObjectInferenceTemplate: "InferenceModel", auditObjectCommunityCopy: "CommunityCopy", auditObjectCommunityStage: "CommunityOperation",
	auditObjectSetting: "Setting", auditObjectPriorityClass: "PriorityClass",
	auditObjectTenant: "Tenant", auditObjectIdentitySource: "UserIdentity",
	auditObjectTerminalSession: "TerminalSession", auditObjectAgentUpgrade: "AgentUpgradeRun",
	auditObjectDebugSession: "DebugSessionRecord", auditObjectKubeCluster: "KubeCluster", auditObjectSlurmCluster: "SlurmCluster",
	auditObjectNetwork: "Network", auditObjectProvider: "Provider", auditObjectPullCredential: "SourceCredential",
	auditObjectPullProxy: "PullProxy", auditObjectPullSourceRule: "PullSourceRule", auditObjectSyncGroup: "SyncGroup",
	auditObjectStorage:  "Storage",
	auditObjectAIConfig: "AIConfig", auditObjectPlatformSSHKey: "PlatformSSHKey",
	auditObjectClusterInvitation: "ClusterInvitation", auditObjectClusterMember: "ClusterAdmission", auditObjectCluster: "ClusterIdentity",
}

// A kind belongs to whom its entity says it does.
func TestAuditObjectOwnersMatchTheEntities(t *testing.T) {
	owners := entityOwners(t)
	for kind, owner := range auditObjectOwners {
		if kind == auditObjectEvent || kind == auditObjectDiagnosticsBundle || kind == auditObjectPlugin || kind == auditObjectPluginOverride {
			// audit_event is about the record itself; diagnostics bundles and
			// plugins live on disk, and plugin overrides live in store/pstate.
			continue
		}
		want := map[string]auditOwner{"tenant.": auditOwnerTenant, "platform.": auditOwnerPlatform}[owners[auditObjectEntities[kind]]]
		if want == 0 || owner != want {
			t.Errorf("%s has owner %d; its entity %q is %q", kind, owner, auditObjectEntities[kind], owners[auditObjectEntities[kind]])
		}
	}
}

// entityOwners is what the Ownership comment of each type says.
func entityOwners(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{}
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			decl, ok := d.(*ast.GenDecl)
			if !ok || decl.Tok != token.TYPE || decl.Doc == nil {
				continue
			}
			if _, owner, found := strings.Cut(decl.Doc.Text(), "Ownership: "); found {
				owners[decl.Specs[0].(*ast.TypeSpec).Name.Name] = strings.TrimSpace(strings.SplitN(owner, "\n", 2)[0])
			}
		}
	}
	return owners
}

// auditMade matches the ways another package can make a store.Audit without
// saying who acts.
var auditMade = regexp.MustCompile(`\bstore\.Audit\{|\bnew\(store\.Audit\)|\bvar\s+\w+\s+store\.Audit\b`)

// Outside this package only the API's audit value of a request makes a
// store.Audit: an empty one compiles, so a caller that has none to pass, a test
// included, takes SystemAudit instead of making one up.
func TestOnlyTheRequestValueMakesAnAudit(t *testing.T) {
	for _, text := range []string{"x(store.Audit{})", "new(store.Audit)", "var a store.Audit"} {
		if !auditMade.MatchString(text) {
			t.Errorf("the scan does not see %q", text)
		}
	}
	const request = "internal/server/api/audit.go"
	seen := false
	root := filepath.Join("..", "..", "..")
	for _, dir := range []string{"cmd", "internal", "test"} {
		if err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			source, err := os.ReadFile(path)
			if err != nil || !auditMade.Match(source) {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			name = filepath.ToSlash(name)
			if name == "internal/server/store/audit_objects_test.go" {
				return nil // the samples above
			}
			if name != request {
				t.Errorf("%s makes a store.Audit; pass on the request's, or store.SystemAudit", name)
			}
			seen = seen || name == request
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if !seen {
		t.Errorf("%s makes no store.Audit any more", request)
	}
}
