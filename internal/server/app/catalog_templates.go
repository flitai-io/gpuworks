package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path"
	"reflect"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/templateexport"
)

// catalogTemplates saves a running deployment as an inference template
// (api.CatalogTemplates): it reads the deployment from the store, tests the
// operations it serves through the gateway and builds the template.
type catalogTemplates struct {
	store *store.Store
	probe templateexport.Prober

	packages *packages.Store
	log      *slog.Logger
}

func (c catalogTemplates) Export(ctx context.Context, deploymentID uint, includeEnv []string) (dto.CatalogTemplateExport, error) {
	source, err := loadTemplateSource(c.store, deploymentID, includeEnv)
	if err != nil {
		return dto.CatalogTemplateExport{}, err
	}
	probe := c.probe
	target := source.instance.UUID
	mode, isPD := pdmode.Lookup(source.input.PDMode)
	if isPD {
		target = ""
	} // Pinned requests go directly to a single instance.
	if probe != nil {
		probe = func(ctx context.Context, id uint, uuid, path string, payload map[string]any) templateexport.ProbeReply {
			reply := c.probe(ctx, id, uuid, path, payload)
			if reply.NoReplica || reply.Message != "" || reply.HTTPStatus >= 400 {
				return reply
			}
			if isPD {
				if source.members[reply.InstanceUUID] != pdmode.RoleDecode || (mode.TwoStage(path) && source.members[reply.PrefillUUID] != pdmode.RolePrefill) {
					reply.Message = "the probe did not complete on the deployment's running PD stages"
				}
			} else if reply.InstanceUUID != target {
				reply.Message = "the probe did not complete on the instance being exported"
			}
			return reply
		}
	}
	if _, err := templateexport.Build(source.input); err != nil {
		return dto.CatalogTemplateExport{}, err
	}
	checks := templateexport.Checks(ctx, probe, deploymentID, target, source.contract)
	if isPD && !slices.ContainsFunc(checks, func(c templateexport.Check) bool { return mode.TwoStage(c.Endpoint) && c.Status != proto.CheckSkip }) {
		checks = append(checks, templateexport.Check{ID: templateexport.CheckOperationReply, Operation: "PD handoff", Status: proto.CheckFail, Code: messages.CheckTemplateOperationNotProbed})
	}
	after, err := loadTemplateSource(c.store, deploymentID, includeEnv)
	if err != nil {
		return dto.CatalogTemplateExport{}, err
	}
	if !reflect.DeepEqual(source.members, after.members) || source.instance.UUID != after.instance.UUID || !reflect.DeepEqual(source.input, after.input) {
		return dto.CatalogTemplateExport{}, templateexport.Unavailable(templateexport.ReasonLaunchChanged, nil)
	}
	source.input.Checks = checks
	out, err := templateexport.Build(source.input)
	if err != nil {
		return dto.CatalogTemplateExport{}, err
	}
	result := catalogTemplateDTO(out)
	if len(source.input.RuntimeAssets) > 0 {
		result.Package, err = c.templatePackage(ctx, deploymentID, out.Model, source.input.RuntimeAssets)
		if err != nil {
			return dto.CatalogTemplateExport{}, err
		}
	}
	return result, nil
}

// Read from the deployment's pinned package even if a later catalog update
// changed or removed the original spec. BuildPackageArchive checks each hash.
func (c catalogTemplates) templatePackage(ctx context.Context, deploymentID uint, model inferencecatalog.InferenceModel, assets []proto.RuntimeAsset) ([]byte, error) {
	// Keep local paths and the underlying storage error out of the user response.
	fail := func(stage string, err error, details ...any) ([]byte, error) {
		log := c.log
		if log == nil {
			log = slog.Default()
		}
		log.With("deployment_id", deploymentID, "model_id", model.ModelID, "stage", stage, "error", err).WarnContext(ctx, "Cannot export deployment attachments", details...)
		return nil, templateexport.Unavailable(templateexport.ReasonTemplateAssets, nil)
	}
	if c.packages == nil {
		return fail("storage", fmt.Errorf("catalog package store unavailable"))
	}
	files := make(map[string][]byte, len(assets))
	for _, ref := range assets {
		data, err := c.packages.ReadAsset(ref.PackageDigest, ref.ModelID, ref.File)
		if err != nil {
			return fail("read", err, "asset", ref.File, "package", ref.PackageDigest[:min(12, len(ref.PackageDigest))])
		}
		files[path.Join("models", model.ModelID, ref.File)] = data
	}
	archive, err := inferencecatalog.BuildPackageArchive(inferencecatalog.FlatCatalog{Models: []inferencecatalog.InferenceModel{model}}, files)
	if err != nil {
		return fail("archive", err)
	}
	return archive, nil
}

func catalogTemplateDTO(out templateexport.Export) dto.CatalogTemplateExport {
	result := dto.CatalogTemplateExport{
		ModelID: out.Model.ModelID, YAML: out.YAML, Verified: out.Verified, Saveable: out.Saveable,
		Checks: []dto.CatalogTemplateCheck{}, Notes: []messages.Warning{}, ExcludedEnv: []string{}, Evidence: out.Evidence,
	}
	if len(out.Model.Specs) > 0 {
		result.SpecName = out.Model.Specs[0].Name
	}
	for _, note := range out.Notes {
		result.Notes = append(result.Notes, messages.NewWarning(note.Code, note.Params))
	}
	for _, check := range out.Checks {
		result.Checks = append(result.Checks, dto.CatalogTemplateCheck{
			ID: check.ID, Operation: check.Operation, Status: check.Status, Code: check.Code,
			Params:  dto.CatalogTemplateCheckParams{Operation: check.Operation, Endpoint: check.Endpoint, HTTPStatus: check.HTTPStatus},
			Message: check.Message(), Evidence: check.Evidence,
		})
	}
	result.ExcludedEnv = append(result.ExcludedEnv, out.ExcludedEnv...)
	return result
}

// templateSource is a loaded deployment: the export input and the API
// contract its operation checks are chosen from.
type templateSource struct {
	input    templateexport.Input
	contract inferenceapi.Contract
	instance store.Instance
	members  map[string]string // instance UUID to serving role; followers never receive a probe
}

// loadTemplateSource reads one deployment and the launches, cards and model
// copies participating in its current topology.
func loadTemplateSource(st *store.Store, id uint, includeEnv []string) (templateSource, error) {
	dep, err := st.GetDeployment(id)
	if err != nil {
		return templateSource{}, err
	}
	if dep.State != store.DeployActive {
		return templateSource{}, templateexport.Unavailable(templateexport.ReasonNotRunning, nil)
	}
	placement, err := planning.ParsePlacement(dep.Placement)
	if err != nil {
		return templateSource{}, fmt.Errorf("deployment %d placement: %w", dep.ID, err)
	}
	overrides, err := deploy.DecodeContainerOverrides([]byte(dep.ContainerOverrides))
	if err != nil {
		return templateSource{}, fmt.Errorf("deployment %d container overrides: %w", dep.ID, err)
	}
	command, err := templateexport.CommandOf(overrides)
	if err != nil {
		return templateSource{}, err
	}
	ranks, err := templateRanks(st, dep, placement.PD)
	if err != nil {
		return templateSource{}, err
	}
	// The decoding leader owns the client-facing contract of a PD deployment.
	if placement.PD != nil {
		decode := slices.IndexFunc(ranks, func(rank templateRank) bool {
			return rank.instance.Role == pdmode.RoleDecode && !rank.instance.Headless
		})
		if decode < 0 {
			return templateSource{}, templateexport.Unavailable(templateexport.ReasonTopologyIncomplete, nil)
		}
		ranks[0], ranks[decode] = ranks[decode], ranks[0]
	}
	instance := ranks[0].instance
	in := templateexport.Input{
		DeploymentID: dep.ID, DeploymentName: dep.Name, Engine: dep.Engine, Image: instance.Image,
		UserEnv: overrides.Env, IncludeEnv: includeEnv, VRAMLimitBytes: dep.VRAMLimitBytes, Command: command,
		HasContainerOverrides: len(overrides.ExtraMounts) > 0 || len(overrides.DockerArgs) > 0 || len(overrides.EnvUnset) > 0 ||
			overrides.ShmBytes > 0 || overrides.ModelMountPath != "" || dep.CPULimitMillis != 0 || dep.MemoryLimitBytes != 0,
	}
	if in.Image == "" {
		in.Image = dep.Image
	}
	if strings.TrimSpace(dep.QuickParams) != "" {
		if err := json.Unmarshal([]byte(dep.QuickParams), &in.Quick); err != nil {
			return templateSource{}, fmt.Errorf("deployment %d quick_params: %w", dep.ID, err)
		}
	}
	if in.UserArgs, err = deploy.ParseArgsText(dep.ExtraArgs); err != nil {
		return templateSource{}, fmt.Errorf("deployment %d extra_args: %w", dep.ID, err)
	}
	if err := templateLayout(dep, placement, ranks, &in); err != nil {
		return templateSource{}, err
	}
	model, err := st.GetModel(dep.ModelID)
	if err != nil {
		return templateSource{}, templateexport.Unavailable(templateexport.ReasonModelMissing, nil)
	}
	selection, err := planning.DeploymentTemplate(dep)
	if err != nil {
		return templateSource{}, err
	}
	contract := inferenceapi.ModelContract(model)
	if dep.TemplateID != 0 {
		if err := loadTemplateSpec(st, dep, selection, &in); err != nil {
			return templateSource{}, err
		}
		if len(selection.APIContract) > 0 {
			var declared inferenceapi.Contract
			if json.Unmarshal(selection.APIContract, &declared) == nil && len(declared.Operations) > 0 {
				if normalized, err := inferenceapi.NormalizeContract(declared); err == nil {
					contract = normalized
				}
			}
		}
	} else if err := loadTemplateModel(st, model, ranks, &in); err != nil {
		return templateSource{}, err
	}
	site := planning.SiteResourceDefault(st.ContainerResourcePolicy())
	members := make(map[string]string, len(ranks))
	var cards []templateexport.GPUFact
	for i, rank := range ranks {
		local := in
		local.GPUs = nil
		node, err := loadTemplateCards(st, rank.instance, &local)
		if err != nil {
			return templateSource{}, err
		}
		if err := verifyTemplateLaunch(dep, rank, node, model, selection, site, &local); err != nil {
			return templateSource{}, err
		}
		if i == 0 {
			in = local
		}
		cards = append(cards, local.GPUs...)
		if rank.instance.Headless {
			members[rank.instance.UUID] = "follower"
		} else {
			members[rank.instance.UUID] = rank.instance.Role
		}
	}
	in.GPUs, in.GPUCount = cards, len(cards)
	// The running instance owns its executable API contract too. The model's
	// editable operations may already describe a later generation.
	var desired proto.InstanceDesiredState
	_ = json.Unmarshal([]byte(instance.DesiredStateJSON), &desired)
	if len(desired.APIContract) > 0 {
		if err := json.Unmarshal(desired.APIContract, &contract); err != nil {
			return templateSource{}, err
		}
	}
	return templateSource{input: in, contract: contract, instance: instance, members: members}, nil
}

// loadTemplateCards reads the cards instance holds from its node, by the hardware
// identity it is bound to.
func loadTemplateCards(st *store.Store, instance store.Instance, in *templateexport.Input) (*store.Node, error) {
	var idents []string
	if strings.TrimSpace(instance.GPUIdents) != "" {
		if err := json.Unmarshal([]byte(instance.GPUIdents), &idents); err != nil {
			return nil, fmt.Errorf("instance %s gpu_idents: %w", instance.UUID, err)
		}
	}
	if len(idents) == 0 {
		return nil, templateexport.Unavailable(templateexport.ReasonNoGPUFacts, nil)
	}
	node, err := st.NodeByID(instance.NodeID)
	if err != nil {
		return nil, templateexport.Unavailable(templateexport.ReasonNoGPUFacts, nil)
	}
	held := map[string]bool{}
	for _, ident := range idents {
		held[ident] = true
	}
	driver := node.NvidiaDriver
	if driver == "" {
		driver = node.GPUDriver
	}
	for _, card := range node.GPUs {
		if held[card.Ident] {
			in.GPUs = append(in.GPUs, templateexport.GPUFact{
				Name: card.Name, Vendor: card.Vendor, MemoryMiB: card.MemoryTotal >> 20,
				ComputeCap: card.ComputeCapability, DriverVersion: driver,
			})
		}
	}
	if len(in.GPUs) != len(idents) || len(held) != len(idents) {
		return nil, templateexport.Unavailable(templateexport.ReasonNoGPUFacts, nil)
	}
	in.GPUCount = len(idents)
	return node, nil
}

// loadTemplateSpec reads the catalog spec the deployment was created from and
// the template layers its snapshot recorded.
func loadTemplateSpec(st *store.Store, dep *store.Deployment, selection deploy.CatalogSelection, in *templateexport.Input) error {
	row, err := st.InferenceModelByID(dep.TemplateID)
	if err != nil {
		return templateexport.Unavailable(templateexport.ReasonTemplateMissing, nil)
	}
	template, err := inferencecatalog.FromFlatStoreModel(*row)
	if err != nil {
		return err
	}
	template.Unsupported = nil
	if len(selection.Unsupported) > 0 {
		if err := json.Unmarshal(selection.Unsupported, &template.Unsupported); err != nil {
			return err
		}
	}
	spec, err := templateSpecFromSnapshot(selection, in.Image)
	if err != nil {
		return err
	}
	in.Template, in.TemplateSpec = &template, &spec
	if selection.ModelID != "" {
		in.Template.ModelID = selection.ModelID
	}
	in.RuntimeAssets = selection.RuntimeAssets
	in.TemplateArgs = append([]string(nil), selection.ExtraArgs...)
	in.TemplateEnv = selection.Env
	// The snapshot records no manual command: the deployment's own command
	// override holds the script it started on (applySpecManualCommand).
	for _, stored := range row.Specs {
		if stored.Name == selection.SpecName && (selection.SpecSource == "" || stored.Source == selection.SpecSource) {
			in.SourceManualCommand = stored.ManualCommand
		}
	}
	return nil
}

// loadTemplateModel reads the facts of a model the catalog may not have: its row,
// and the copies the running instance reads, which say which commit it ran.
func loadTemplateModel(st *store.Store, model *store.Model, ranks []templateRank, in *templateexport.Input) error {
	facts := templateexport.ModelFacts{
		Source: model.Source, RepoID: model.SourceID, Subfolder: model.ArtifactSubfolder, Name: model.Name,
		Quantization: firstNonEmptyText(model.QuantLabel, model.Precision, model.Dtype),
		WeightBytes:  model.WeightBytes, ContextLength: model.ContextLength, ConfigJSON: model.Meta,
		Operations: inferenceapi.ModelContract(model).Operations,
	}
	if strings.TrimSpace(model.InputModalities) != "" {
		if err := json.Unmarshal([]byte(model.InputModalities), &facts.InputModalities); err != nil {
			return fmt.Errorf("model %d input_modalities: %w", model.ID, err)
		}
	}
	ids := make([]uint, 0, len(ranks))
	for _, rank := range ranks {
		ids = append(ids, rank.instance.ID)
	}
	reads, err := st.InstanceModelFiles(ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		before := len(facts.ResolvedRevisions)
		for _, read := range reads[id] {
			if read.ModelID != model.ID {
				continue
			}
			file, err := st.ModelFileByID(read.ModelFileID)
			if err != nil {
				return err
			}
			facts.ResolvedRevisions = append(facts.ResolvedRevisions, file.Revision)
			if facts.WeightBytes == 0 {
				facts.WeightBytes = file.SizeBytes
			}
		}
		if len(facts.ResolvedRevisions) == before {
			facts.ResolvedRevisions = append(facts.ResolvedRevisions, model.Revision)
		}
	}
	in.Model = facts
	in.KVBytesPerToken = planning.CatalogKVBytesPerToken(st, nil, model, in.Engine)
	return nil
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
