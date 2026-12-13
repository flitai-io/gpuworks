package menu

import (
	"net/url"
	"strconv"
)

// The console addresses the server hands out (the platform API for apps'
// console_path and deploy_path, a job run's result_url): each is built here
// and nowhere else, and each opens a route in ConsolePages
// (TestConsoleAddressesOpenAConsolePage), so an address cannot name a page
// the console does not have.

// DeploymentPath opens deployment id on the deployments page.
func DeploymentPath(id uint) string {
	return "/deployments?" + url.Values{"deployment": {strconv.FormatUint(uint64(id), 10)}}.Encode()
}

// BenchmarkRunPath is the page of benchmark run id (the console shows
// benchmark runs among its evaluations).
func BenchmarkRunPath(id uint) string {
	return "/evaluations/" + strconv.FormatUint(uint64(id), 10)
}

// ModelPath opens model id's details on the models page.
func ModelPath(id uint) string {
	return "/models?" + url.Values{"detail": {strconv.FormatUint(uint64(id), 10)}}.Encode()
}

// DeployModelPath opens the deploy page with model id chosen.
func DeployModelPath(id uint) string {
	return "/deploy?" + url.Values{"model": {strconv.FormatUint(uint64(id), 10)}}.Encode()
}

// JobRunPath is the page of app job run id.
func JobRunPath(id string) string {
	return "/tasks/job-runs/" + url.PathEscape(id)
}

// AppOpenPathPrefix starts every address that opens an app instance's page.
const AppOpenPathPrefix = "/apps/open/"

// AppOpenPath opens instance name's page key (its default view when key is
// ""): /apps/open/<name>[/<key>]. The page's parameters go in its query.
func AppOpenPath(name, key string) string {
	out := AppOpenPathPrefix + url.PathEscape(name)
	if key != "" {
		out += "/" + url.PathEscape(key)
	}
	return out
}

// AppInstancePath is the page of app instance id.
func AppInstancePath(id string) string {
	return "/apps/instances/" + url.PathEscape(id)
}
