package menu

// Built-in group ids. They are the ids console extensions already file their
// entries under (ui/src/extensions), so they never change.
const (
	GroupOverview      = "overview"
	GroupObservability = "observability"
	GroupCompute       = "compute"
	GroupModels        = "models"
	GroupInference     = "inference"
	GroupApps          = "apps"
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
// built-in group and entry, its stable id, route, icon and who may see it:
// the roles, and the core actions its page reads with (Reads, any one
// serves) or exists for (Action).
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
		{ID: GroupApps, LabelKey: "apps:navigation"},
		{ID: GroupAdmin, LabelKey: "navigation.groups.admin"},
	},
	Items: []CatalogItem{
		page("dashboard", GroupOverview, "/dashboard", "navigation.dashboard", "dashboard", "fleet.read"),

		page("monitor", GroupObservability, "/monitor", "navigation.monitor", "monitor", "fleet.read"),
		page("scheduling", GroupObservability, "/scheduling", "navigation.scheduling", "scheduling", "fleet.read"),
		page("analytics", GroupObservability, "/analytics", "navigation.analytics", "analytics", "usage.read"),
		// Every task in one list: what users submitted and what the
		// platform runs. A job run's page (/tasks/job-runs/:id) files under
		// it (ADR 0149).
		page("task_center", GroupObservability, "/tasks", "tasks:navigation", "tasks", "fleet.read"),

		// External platforms provide nodes, so they sit above them. Public
		// and private clouds and Kubernetes clusters share one list;
		// /zstack and /kubernetes redirect to it.
		page("providers", GroupCompute, "/providers", "navigation.platforms", "platforms", "providers.read"),
		page("nodes", GroupCompute, "/nodes", "navigation.nodes", "nodes", "nodes.read"),
		page("gpus", GroupCompute, "/gpus", "navigation.gpus", "gpus", "fleet.read"),
		page("storage", GroupCompute, "/storage", "navigation.storage", "storage", "storages.read"),
		page("networks", GroupCompute, "/networks", "navigation.networks", "networks", "networks.read"),

		page("models", GroupModels, "/models", "navigation.models", "models", "models.read"),
		page("inference_templates", GroupModels, "/inference-templates", "navigation.inferenceTemplates", "inference_templates", "templates.read"),
		page("images", GroupModels, "/images", "navigation.images", "images", "images.read"),

		// Deploying is the list's create action, so /deploy highlights the list.
		with(page("deployments", GroupInference, "/deployments", "navigation.deployments", "deployments", "deployments.read"), "deploy"),
		page("batches", GroupInference, "/batches", "navigation.batches", "batches", "batches.read"),
		page("playground", GroupInference, "/playground/chat", "navigation.playground", "playground", "playground.use"),
		page("evaluations", GroupInference, "/evaluations", "navigation.evaluations", "evaluations", "benchmarks.read"),

		// Apps are tools that run on the nodes and use the deployed models
		// (ADR 0144): the installed apps (importing one included), then
		// their instances, under which an instance's own page and the older
		// /apps addresses file. An administrator's: apps are platform data.
		acting(page("app_center", GroupApps, "/apps/catalog", "apps:nav.catalog", "apps"), "apps.read", RoleAdmin),
		with(acting(page("my_apps", GroupApps, "/apps/instances", "apps:nav.instances", "app_instances"), "apps.read", RoleAdmin), "apps"),

		page("api_keys", GroupAdmin, "/apikeys", "navigation.apiKeys", "api_keys", "apikeys.read", "platform_tokens.manage"),
		page("logs", GroupAdmin, "/logs", "navigation.logs", "logs", "logs.read"),
		page(SettingsItem, GroupAdmin, "/settings", "navigation.settings", "settings", "settings.read"),
		// Only a platform administrator manages tenants: the role ceiling
		// offers tenants.manage to them alone, and the server offers the
		// page only while a tenant can be created or one besides the
		// default exists (ADR 0136 decision 11.7).
		offered(acting(page(TenantsItem, GroupAdmin, "/tenants", "tenants:menu", "tenants"), "tenants.manage", RoleAdmin), OfferTenants),
	},
}

// TenantsItem is the tenants entry: it needs tenants.manage itself rather
// than reading with one of several actions.
const TenantsItem = "tenants"

// page is a built-in entry opening path, whose page reads with any one of
// reads (the core actions of the routes its main view reads,
// TestBuiltinEntriesNameTheActionsTheirPagesRead).
func page(id, group, path, labelKey, icon string, reads ...string) CatalogItem {
	return CatalogItem{ID: id, Group: group, LabelKey: labelKey, Icon: icon,
		Target: Target{Kind: TargetInternal, Path: path}, Source: SourceBuiltin, Reads: reads}
}

// acting makes it an entry for viewers who may take action, shown to roles.
func acting(it CatalogItem, action string, roles ...Role) CatalogItem {
	it.Action, it.Roles = action, roles
	return it
}

// OfferTenants is the tenants page's offer: the console manifest's
// tenants_available.
const OfferTenants = "tenants"

// offered makes it an entry shown only to viewers the server offers offer.
func offered(it CatalogItem, offer string) CatalogItem {
	it.Offer = offer
	return it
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
