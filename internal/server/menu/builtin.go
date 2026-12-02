package menu

// Built-in group ids. They are the ids console extensions already file their
// entries under (ui/src/extensions), so they never change.
const (
	GroupOverview      = "overview"
	GroupObservability = "observability"
	GroupCompute       = "compute"
	GroupModels        = "models"
	GroupInference     = "inference"
	GroupAdmin         = "admin"
)

// SettingsItem is the settings entry. Menu management lives on the settings
// page, so administrators always keep this entry (lock-out prevention): a
// save that would hide it from them is refused, and Resolve shows it to them
// whatever the stored overrides say.
const SettingsItem = "settings"

// DefaultLanding is the item "/" opens when the administrator chose none, or
// chose one the viewer does not see.
const DefaultLanding = "dashboard"

// builtin is the console's side menu as it ships: the one definition of every
// built-in group and entry, its stable id, route, icon and who may see it.
// Monitoring and analysis come first, then the resources work builds on
// (compute, models), then serving, and administration last, where the log
// search sits with the API keys. A new entry goes to the end of its group so
// existing entries keep their place; ids are never reused or renamed, since
// administrators' overrides are keyed by them.
var builtin = Catalog{
	Groups: []CatalogGroup{
		{ID: GroupOverview},
		{ID: GroupObservability, LabelKey: "navigation.groups.observability"},
		{ID: GroupCompute, LabelKey: "navigation.groups.compute"},
		{ID: GroupModels, LabelKey: "navigation.groups.models"},
		{ID: GroupInference, LabelKey: "navigation.groups.inference"},
		{ID: GroupAdmin, LabelKey: "navigation.groups.admin"},
	},
	Items: []CatalogItem{
		page("dashboard", GroupOverview, "/dashboard", "navigation.dashboard", "dashboard"),

		page("monitor", GroupObservability, "/monitor", "navigation.monitor", "monitor"),
		page("scheduling", GroupObservability, "/scheduling", "navigation.scheduling", "scheduling"),
		page("analytics", GroupObservability, "/analytics", "navigation.analytics", "analytics"),

		// External platforms provide nodes, so they sit above them. Public
		// and private clouds and Kubernetes clusters share one list;
		// /zstack and /kubernetes redirect to it.
		page("providers", GroupCompute, "/providers", "navigation.platforms", "platforms"),
		page("nodes", GroupCompute, "/nodes", "navigation.nodes", "nodes"),
		page("gpus", GroupCompute, "/gpus", "navigation.gpus", "gpus"),
		page("storage", GroupCompute, "/storage", "navigation.storage", "storage"),
		page("networks", GroupCompute, "/networks", "navigation.networks", "networks"),

		page("models", GroupModels, "/models", "navigation.models", "models"),
		page("inference_templates", GroupModels, "/inference-templates", "navigation.inferenceTemplates", "inference_templates"),
		page("images", GroupModels, "/images", "navigation.images", "images"),

		// Deploying is the list's create action, so /deploy highlights the list.
		with(page("deployments", GroupInference, "/deployments", "navigation.deployments", "deployments"), "deploy"),
		page("batches", GroupInference, "/batches", "navigation.batches", "batches"),
		page("playground", GroupInference, "/playground/chat", "navigation.playground", "playground"),
		page("evaluations", GroupInference, "/evaluations", "navigation.evaluations", "evaluations"),

		page("api_keys", GroupAdmin, "/apikeys", "navigation.apiKeys", "api_keys"),
		page("logs", GroupAdmin, "/logs", "navigation.logs", "logs"),
		page(SettingsItem, GroupAdmin, "/settings", "navigation.settings", "settings"),
	},
}

func page(id, group, path, labelKey, icon string) CatalogItem {
	return CatalogItem{ID: id, Group: group, LabelKey: labelKey, Icon: icon,
		Target: Target{Kind: TargetInternal, Path: path}, Source: SourceBuiltin}
}

func with(it CatalogItem, also ...string) CatalogItem {
	it.Also = also
	return it
}

// Builtin returns the built-in catalog. Callers get their own slices.
func Builtin() Catalog {
	out := Catalog{Groups: append([]CatalogGroup(nil), builtin.Groups...), Items: make([]CatalogItem, len(builtin.Items))}
	copy(out.Items, builtin.Items)
	return out
}
