package menu

// Icons are the names of the menu's icon set: the icons the built-in entries
// use and the ones an administrator may pick for a custom entry, in the
// order the picker shows them. The console draws each name
// (ui/src/app/menu/menuIcons.ts); TestConsoleDrawsEveryMenuIcon keeps the
// two lists equal.
var Icons = []string{
	"dashboard", "monitor", "scheduling", "analytics", "tasks",
	"platforms", "nodes", "gpus", "storage", "networks", "kubernetes", "slurm",
	"models", "inference_templates", "images",
	"deployments", "batches", "playground", "evaluations",
	"apps", "app_instances",
	"api_keys", "logs", "settings", "tenants",
	"link", "document", "globe", "terminal", "history", "notifications", "assistant", "user", "branch",
}

// DefaultContributedIcon is drawn for a contributed entry whose icon is not
// in the set.
const DefaultContributedIcon = "document"

var iconSet = func() map[string]bool {
	m := make(map[string]bool, len(Icons))
	for _, name := range Icons {
		m[name] = true
	}
	return m
}()

// KnownIcon reports whether name is in the menu's icon set.
func KnownIcon(name string) bool { return iconSet[name] }
