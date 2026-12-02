package deployment

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestDistributedTemplateTPIsUsedInEvaluationAndCreate(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	preview, err := svc.Evaluate(context.Background(), dto.EvaluateRequest{DeployRequest: request})
	if err != nil || !preview.OK || preview.Parallelism == nil {
		t.Fatalf("evaluate failed: error=%v, errors=%v, warnings=%v", err, preview.Errors, preview.Warnings)
	}
	if p := preview.Parallelism; p.TP != 16 || p.PP != 1 || p.GPUsPerNode != 8 {
		t.Fatalf("evaluate TP=%d PP=%d GPUs/node=%d, want TP16 PP1 and eight GPUs per node", p.TP, p.PP, p.GPUsPerNode)
	}
	if len(preview.RankCommands) != 2 {
		t.Fatalf("evaluate generated %d rank commands", len(preview.RankCommands))
	}
	for index, rank := range preview.RankCommands {
		tp := slices.Index(rank.Argv, "--tensor-parallel-size")
		pp := slices.Index(rank.Argv, "--pipeline-parallel-size")
		if rank.NodeRank != index || tp < 0 || tp == len(rank.Argv)-1 || rank.Argv[tp+1] != "16" ||
			(pp >= 0 && (pp == len(rank.Argv)-1 || rank.Argv[pp+1] != "1")) ||
			slices.Contains(rank.Argv, "--headless") != (index > 0) {
			t.Fatalf("rank %d: %v", index, rank.Argv)
		}
	}
	deployment, err := svc.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	var p struct{ TP, PP int }
	if err := json.Unmarshal([]byte(deployment.Placement), &p); err != nil || p.TP != 16 || p.PP != 1 {
		t.Fatalf("stored placement=%s, want TP16 PP1: %v", deployment.Placement, err)
	}
}

func TestDistributedRankLocalTPAllowsExplicitDegrees(t *testing.T) {
	for _, tc := range []struct {
		name          string
		tp, dp, cards int
	}{
		{"cross-node", 16, 1, 8}, {"partial", 4, 1, 2}, {"data-parallel", 4, 4, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, request := distributedTemplateFixture(t, 8)
			setDistributedTemplateResolver(t, svc, request.TemplateSpecName, "def resolve(gpu):\n    return {\"TP_SIZE\": gpu.count}")
			request.Placement = &placement.Document{TP: degree(tc.tp), PP: degree(1)}
			if tc.dp > 1 {
				request.ExtraArgs = fmt.Sprintf("--data-parallel-size %d", tc.dp)
			}
			preview, err := svc.Evaluate(t.Context(), dto.EvaluateRequest{DeployRequest: request})
			if err != nil || !preview.OK || preview.Parallelism == nil || preview.Parallelism.TP != tc.tp || preview.Parallelism.GPUsPerNode != tc.cards || len(preview.RankCommands) != 2 {
				t.Fatalf("evaluate %+v: %v", preview, err)
			}
			for _, rank := range preview.RankCommands {
				i := slices.Index(rank.Argv, "--tensor-parallel-size")
				if i < 0 || i+1 >= len(rank.Argv) || rank.Argv[i+1] != fmt.Sprint(tc.tp) {
					t.Fatalf("rank %d: %v", rank.NodeRank, rank.Argv)
				}
			}
			created, err := svc.Create(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			var p struct{ TP, PP int }
			if err := json.Unmarshal([]byte(created.Placement), &p); err != nil || p.TP != tc.tp || p.PP != 1 {
				t.Fatalf("stored %s: %v", created.Placement, err)
			}
		})
	}
}

func TestDistributedTemplateTPRefusesInsufficientFollowerCapacity(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 6)
	preview, err := svc.Evaluate(context.Background(), dto.EvaluateRequest{DeployRequest: request})
	if err != nil || preview.OK || len(preview.Errors) == 0 || len(preview.RankCommands) != 0 {
		t.Fatalf("expected evaluate to refuse 8+6 cards, got %+v / %v", preview, err)
	}
	if created, err := svc.Create(context.Background(), request); created != nil || KindOf(err) != KindInvalid {
		t.Fatalf("expected create to refuse 8+6 cards, got %v / %v", created, err)
	}
}

func TestDistributedTemplateTPRejectsConflictingExplicitPlacement(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	request.Engine = ""
	request.Placement = &placement.Document{TP: degree(8), PP: degree(2)}
	preview, err := svc.Evaluate(context.Background(), dto.EvaluateRequest{DeployRequest: request})
	if err != nil || preview.OK || len(preview.Errors) != 1 ||
		preview.Errors[0].Field != "placement.tp" || preview.Errors[0].Code != messages.ErrorDistributedTemplateTPMismatch || preview.Errors[0].Params["required"] != 16 || preview.Errors[0].Params["actual"] != 8 {
		t.Fatalf("expected a TP field error before launch, got %v / %+v", err, preview.Errors)
	}
	if created, err := svc.Create(context.Background(), request); created != nil ||
		KindOf(err) != KindInvalid || !strings.Contains(err.Error(), "requires TP16") {
		t.Fatalf("expected create to reject TP8 before persisting, got %v / %v", created, err)
	}
}

func hasCommandMismatch(errors []dto.FieldError) bool {
	for _, e := range errors {
		if e.Field == "extra_args" && e.Code == messages.ErrorDistributedTemplateTPMismatch && e.Params["source"] == "command" && e.Params["actual"] == 8 && e.Params["required"] == 16 {
			return true
		}
	}
	return false
}

func TestDistributedTemplateTPRejectsConflictingLaunchArgsBeforeCreate(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	updateDistributedTemplate(t, svc, request.TemplateSpecName, "args", `["--tensor-parallel-size","8","--pipeline-parallel-size","2"]`)

	preview, err := svc.Evaluate(context.Background(), dto.EvaluateRequest{DeployRequest: request})
	if err != nil || preview.OK || !hasCommandMismatch(preview.Errors) {
		t.Fatalf("evaluate accepted conflicting flags: %+v / %v", preview.Errors, err)
	}
	created, err := svc.Create(context.Background(), request)
	if created != nil || KindOf(err) != KindInvalid || !strings.Contains(err.Error(), "command provides TP8") {
		t.Fatalf("create did not refuse conflicting flags: %v / %v", created, err)
	}
}

func TestDistributedTemplateTPRejectsFixedCommandsAfterExpansion(t *testing.T) {
	for _, tc := range []struct{ name, args, detail string }{
		{"resolver variables", `["--tensor-parallel-size","${ENGINE_TP}","--pipeline-parallel-size","${ENGINE_PP}"]`, "command provides TP8"},
		{"vLLM short flag", `["-tp","8","-pp","2"]`, "command provides TP8"},
		{"TP override alone", `["-tp","8"]`, "command provides TP8"},
		{"conflicting aliases", `["--tensor-parallel-size","16","-tp=8"]`, "conflicting values"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, request := distributedTemplateFixture(t, 8)
			setDistributedTemplateResolver(t, svc, request.TemplateSpecName, `
def resolve(gpu):
    return {"TP_SIZE": 16, "ENGINE_TP": 8, "ENGINE_PP": 2}
`)
			updateDistributedTemplate(t, svc, request.TemplateSpecName, "args", tc.args)
			request.Placement = &placement.Document{TP: degree(16), PP: degree(1)}
			preview, err := svc.Evaluate(t.Context(), dto.EvaluateRequest{DeployRequest: request})
			if err != nil || preview.OK || !(hasCommandMismatch(preview.Errors) || tc.name == "conflicting aliases" && strings.Contains(fmt.Sprint(preview.Errors), tc.detail)) {
				t.Fatalf("evaluate=%+v, error=%v", preview.Errors, err)
			}
			created, err := svc.Create(t.Context(), request)
			if created != nil || KindOf(err) != KindInvalid || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("create=%v, error=%v", created, err)
			}
		})
	}
}

func TestDistributedTemplateTPRejectsFixedCardSets(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	setDistributedTemplateResolver(t, svc, request.TemplateSpecName, `
def resolve(gpu):
    if gpu.count != 8:
        return reject("Needs eight cards per rank")
    return {"TP_SIZE": 16}
`)
	for _, tc := range []struct {
		placement    *placement.Document
		detail, code string
	}{
		{&placement.Document{TP: degree(8), PP: degree(1)}, "Needs eight cards per rank", messages.ErrorDistributedTemplateResolver},
		{&placement.Document{TP: degree(8), PP: degree(2), GPUs: []int{0, 1, 2, 3}}, "does not fit the 4 pinned", messages.ErrorPlacementParallelCardsMismatch},
	} {
		request.Placement = tc.placement
		preview, err := svc.Evaluate(t.Context(), dto.EvaluateRequest{DeployRequest: request})
		if err != nil || preview.OK || len(preview.Errors) == 0 || preview.Errors[0].Code != tc.code {
			t.Fatalf("preview %v: %v", preview.Errors, err)
		}
		created, err := svc.Create(t.Context(), request)
		if created != nil || KindOf(err) != KindInvalid || !containsProductCode(err, tc.code) || !strings.Contains(err.Error(), tc.detail) {
			t.Fatalf("create=%v, error=%v, want %q", created, err, tc.detail)
		}
	}
}

func TestDistributedTemplateTPRecommendsThreeCardsPerRank(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	setDistributedTemplateResolver(t, svc, request.TemplateSpecName, `
def resolve(gpu):
    if gpu.count != 3:
        return reject("Needs three cards per rank")
    return {"TP_SIZE": 6}
`)
	preview, err := svc.Evaluate(t.Context(), dto.EvaluateRequest{DeployRequest: request})
	if p := preview.Parallelism; err != nil || !preview.OK || p == nil || p.TP != 6 || p.PP != 1 || p.GPUsPerNode != 3 {
		t.Fatalf("evaluate parallelism=%+v, errors=%+v, err=%v", p, preview.Errors, err)
	}
	// Submit the original unset degrees, independently of any preview normalization.
	request.Placement = nil
	created, err := svc.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct{ TP, PP int }
	if err := json.Unmarshal([]byte(created.Placement), &stored); err != nil || stored.TP != 6 || stored.PP != 1 {
		t.Fatalf("stored placement=%s, want TP6 PP1: %v", created.Placement, err)
	}
}

func TestDistributedTemplateTPRejectsSubsetOfPins(t *testing.T) {
	svc, req := distributedTemplateFixture(t, 8)
	setDistributedTemplateResolver(t, svc, req.TemplateSpecName, "def resolve(gpu):\n    if gpu.count != 3: return reject(\"needs three cards\")\n    return {\"TP_SIZE\":6}")
	req.Placement = &placement.Document{GPUs: []int{0, 1, 2, 3}, PP: degree(1)}
	preview, err := svc.Evaluate(t.Context(), dto.EvaluateRequest{DeployRequest: req})
	if err != nil || preview.OK || len(preview.Errors) == 0 || preview.Errors[0].Code != messages.ErrorDistributedTemplateResolver {
		t.Fatalf("preview %+v: %v", preview.Errors, err)
	}
	created, err := svc.Create(t.Context(), req)
	if created != nil || !containsProductCode(err, messages.ErrorDistributedTemplateResolver) {
		t.Fatalf("created %v: %v", created, err)
	}
}

func TestDistributedTemplateTPUsesPinnedCardBudget(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	setDistributedTemplateResolver(t, svc, request.TemplateSpecName, `
def resolve(gpu):
    if gpu.count != 4:
        return reject("Requires four cards per rank")
    return {"TP_SIZE": 8}
`)
	request.Placement = &placement.Document{GPUs: []int{0, 1, 2, 3}, PP: degree(1)}

	preview, err := svc.Evaluate(context.Background(), dto.EvaluateRequest{DeployRequest: request})
	if p := preview.Parallelism; err != nil || !preview.OK || p == nil || p.TP != 8 || p.PP != 1 || p.GPUsPerNode != 4 {
		t.Fatalf("evaluate parallelism=%+v errors=%+v err=%v, want TP8 PP1 on four cards per node", p, preview.Errors, err)
	}
	// Evaluate normalizes the placement map. Submit independently with TP omitted.
	request.Placement = &placement.Document{GPUs: []int{0, 1, 2, 3}, PP: degree(1)}
	created, err := svc.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct{ TP, PP int }
	if err := json.Unmarshal([]byte(created.Placement), &stored); err != nil || stored.TP != 8 || stored.PP != 1 {
		t.Fatalf("stored placement=%s, want TP8 PP1: %v", created.Placement, err)
	}
}

func TestDistributedTemplateTPPrefersSchedulableCards(t *testing.T) {
	svc, request := distributedTemplateFixture(t, 8)
	setDistributedTemplateResolver(t, svc, request.TemplateSpecName, `
def resolve(gpu):
    if gpu.min_memory_gib < 32:
        return {"TP_SIZE": 2}
    return {"TP_SIZE": 4}
`)
	result := svc.d.Store.DB().Model(&store.GPU{}).Where(`"index" IN ?`, []int{0, 1}).Updates(
		map[string]any{"memory_total": int64(16) << 30, "scheduling_stopped": true},
	)
	if result.Error != nil || result.RowsAffected != 4 {
		t.Fatalf("stop GPUs: rows=%d, err=%v", result.RowsAffected, result.Error)
	}

	request.Placement = &placement.Document{TP: degree(4), PP: degree(1)}
	preview, err := svc.Evaluate(context.Background(), dto.EvaluateRequest{DeployRequest: request})
	if err != nil || !preview.OK || len(preview.RankCommands) != 2 {
		t.Fatalf("evaluate ranks=%d errors=%+v err=%v", len(preview.RankCommands), preview.Errors, err)
	}
	if _, err := svc.Create(context.Background(), request); err != nil {
		t.Fatal(err)
	}
}

func setDistributedTemplateResolver(t *testing.T, svc *Service, name, resolver string) {
	t.Helper()
	encoded, err := json.Marshal(map[string]string{"language": "starlark", "resolver": resolver})
	if err != nil {
		t.Fatal(err)
	}
	updateDistributedTemplate(t, svc, name, "placement", string(encoded))
}

func updateDistributedTemplate(t *testing.T, svc *Service, name, column, value string) {
	t.Helper()
	result := svc.d.Store.DB().Model(&store.InferenceSpecRow{}).Where("name = ?", name).Update(column, value)
	if result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("update template %s: rows=%d, err=%v", column, result.RowsAffected, result.Error)
	}
}

func distributedTemplateFixture(t *testing.T, followerCards int) (*Service, dto.DeployRequest) {
	t.Helper()
	st := newAcquisitionStore(t)
	compute, err := st.CreateNetwork(&store.Network{
		Name: "npu", Type: netplan.TypeAcceleratorRDMA,
		Roles: store.EncodeStringList([]string{netplan.RoleCompute}),
	})
	if err != nil {
		t.Fatal(err)
	}
	uuids := []string{"npu-a", "npu-b"}
	for rank, uuid := range uuids {
		node, err := st.RegisterNode(uuid, store.HashToken(uuid), uuid)
		if err != nil {
			t.Fatal(err)
		}
		status := proto.NodeStatus{
			Sys:     proto.SysInfo{Hostname: uuid, OS: "linux", Arch: "arm64", GPUVendor: "ascend", Framework: "cann", FrameworkVersion: "8.5", RuntimeDriver: "docker"},
			Network: testManagement(fmt.Sprintf("192.0.2.%d", rank+1)),
		}
		cards := 8
		if rank == 1 {
			cards = followerCards
		}
		for card := range cards {
			status.GPUs = append(status.GPUs, proto.GPUInfo{
				Index: card, Name: "Ascend 910B4", Vendor: "ascend", MemoryTotalBytes: 32 << 30, Healthy: true,
			})
			status.Network.AcceleratorPorts = append(status.Network.AcceleratorPorts, proto.AcceleratorPort{
				Name: fmt.Sprintf("npu%d", card), Index: card, IP: fmt.Sprintf("198.51.100.%d", rank*8+card+1),
				Netmask: "255.255.255.0", State: "UP",
			})
		}
		if err := st.UpdateNodeStatus(uuid, status); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: compute.ID, NodeID: node.ID}); err != nil {
			t.Fatal(err)
		}
	}
	fixture := deploymentFlatFixture()
	fixture.Unsupported = ""
	spec := &fixture.Specs[0]
	spec.Name = "w8a8-vllm-910b4-tp16"
	spec.GPUs = `{"vendor":"ascend","name":"910B4"}`
	spec.Args = `["--max-model-len","1024"]`
	spec.Entrypoint = `["/opt/gpuworks/recipes/glm53-flash-ascend-tp16/launch.sh"]`
	spec.PreStartArgv = ""
	placement, err := json.Marshal(map[string]string{"language": "starlark", "resolver": `
def resolve(gpu):
    if gpu.nnodes != 2 or gpu.min_memory_gib < 32:
        return reject("Requires two nodes with at least 32 GiB per card")
    return {"TP_SIZE": 16}
`})
	if err != nil {
		t.Fatal(err)
	}
	spec.Placement = string(placement)
	if err := st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
		t.Fatal(err)
	}
	template, err := st.InferenceModelByModelID(fixture.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{Store: st}), dto.DeployRequest{
		Name: "template-tp16", Engine: "vllm", TemplateID: template.ID, TemplateSpecName: spec.Name,
		NNodes: 2, NodeUUIDs: uuids,
	}
}
