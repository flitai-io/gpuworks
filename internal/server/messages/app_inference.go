package messages

import "net/http"

// Codes of the platform API's members for the built-in inference side
// (docs/reference/app-platform-api.md "Deployments", "Benchmarks",
// "Directory"; ADR 0155), raised by package appplatform and the console's
// handlers it reaches, answered with the management API's error body.
const (
	// ErrorAppPlatformMemberNotPermitted: instance {name} does not declare
	// x-gpuworks.platform: [{member}] on the service that called.
	ErrorAppPlatformMemberNotPermitted = "APP_PLATFORM_MEMBER_NOT_PERMITTED"
	// ErrorAppDeploymentNotFound: instance {name} created no deployment
	// {id} (another's, or none, is not found).
	ErrorAppDeploymentNotFound = "APP_DEPLOYMENT_NOT_FOUND"
	// ErrorAppBenchmarkNotFound: instance {name} started no benchmark run
	// {id}.
	ErrorAppBenchmarkNotFound = "APP_BENCHMARK_NOT_FOUND"
	// ErrorAppPlatformDeploymentsLimit: instance {name} already has {limit}
	// deployments it created that are not being deleted.
	ErrorAppPlatformDeploymentsLimit = "APP_PLATFORM_DEPLOYMENTS_LIMIT"
	// ErrorAppPlatformBenchmarksLimit: instance {name} already has {limit}
	// benchmark runs it started that have not ended.
	ErrorAppPlatformBenchmarksLimit = "APP_PLATFORM_BENCHMARKS_LIMIT"
)

// AppInferenceHTTPStatus is the HTTP status of each code above.
var AppInferenceHTTPStatus = map[string]int{
	ErrorAppPlatformMemberNotPermitted: http.StatusForbidden,
	ErrorAppDeploymentNotFound:         http.StatusNotFound,
	ErrorAppBenchmarkNotFound:          http.StatusNotFound,
	ErrorAppPlatformDeploymentsLimit:   http.StatusConflict,
	ErrorAppPlatformBenchmarksLimit:    http.StatusConflict,
}
