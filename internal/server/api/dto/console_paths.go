package dto

import (
	"net/url"
	"strconv"
)

// The console addresses the server hands out (the platform API for apps'
// console_path and deploy_path, a job run's result_url, an app page's
// open_url, an app task's link): each is built here and nowhere else, and
// each opens a route in menu.ConsolePages, the console's route table
// (TestConsoleAddressesOpenAConsolePage), so an address cannot name
// a page the console does not have.

// DeploymentConsolePath opens deployment id on the deployments page.
func DeploymentConsolePath(id uint) string {
	return "/deployments?" + url.Values{"deployment": {strconv.FormatUint(uint64(id), 10)}}.Encode()
}

// BenchmarkRunConsolePath is the page of benchmark run id (the console shows
// benchmark runs among its evaluations).
func BenchmarkRunConsolePath(id uint) string {
	return "/evaluations/" + strconv.FormatUint(uint64(id), 10)
}

// ModelConsolePath opens model id's details on the models page.
func ModelConsolePath(id uint) string {
	return "/models?" + url.Values{"detail": {strconv.FormatUint(uint64(id), 10)}}.Encode()
}

// DeployModelConsolePath opens the deploy page with model id chosen.
func DeployModelConsolePath(id uint) string {
	return "/deploy?" + url.Values{"model": {strconv.FormatUint(uint64(id), 10)}}.Encode()
}

// JobRunConsolePath is the page of app job run id.
func JobRunConsolePath(id string) string {
	return "/tasks/job-runs/" + url.PathEscape(id)
}

// AppOpenConsolePathPrefix starts every address that opens an app instance's page.
const AppOpenConsolePathPrefix = "/apps/open/"

// AppOpenConsolePath opens instance name's page key (its default view when key is
// ""): /apps/open/<name>[/<key>]. The page's parameters go in its query.
func AppOpenConsolePath(name, key string) string {
	out := AppOpenConsolePathPrefix + url.PathEscape(name)
	if key != "" {
		out += "/" + url.PathEscape(key)
	}
	return out
}

// AppInstanceConsolePath is the page of app instance id.
func AppInstanceConsolePath(id string) string {
	return "/apps/instances/" + url.PathEscape(id)
}
