package messages

// Codes of apps calling apps and of opening an app's page
// (docs/how-to/run-apps.md "Calling another app", "Opening a page"). Raised
// by packages apps and appentry; the body is the management API's error
// shape on the node-local endpoint and on /api/v1/apps/... alike.
const (
	// ErrorAppInstanceNameUnknown: no app instance is named {name}.
	ErrorAppInstanceNameUnknown = "APP_INSTANCE_NAME_UNKNOWN"
	// ErrorAppCallTokenInvalid: the call carries no apps token, or not the
	// one of the instance whose endpoint it came through (an old
	// generation's token, the gateway key).
	ErrorAppCallTokenInvalid = "APP_CALL_TOKEN_INVALID"
	// ErrorAppCallNotPermitted: instance {name} does not declare
	// x-gpuworks.calls, so it may not call other apps.
	ErrorAppCallNotPermitted = "APP_CALL_NOT_PERMITTED"
	// ErrorAppCallNotRunning: instance {name} is not running ({state});
	// retry once it runs.
	ErrorAppCallNotRunning = "APP_CALL_NOT_RUNNING"
	// ErrorAppCallAPINotOffered: instance {name} offers no API covering
	// {path}.
	ErrorAppCallAPINotOffered = "APP_CALL_API_NOT_OFFERED"
	// ErrorAppCallMethodNotAllowed: API {api} of instance {name} does not
	// take {method}; it takes {allowed}.
	ErrorAppCallMethodNotAllowed = "APP_CALL_METHOD_NOT_ALLOWED"
	// ErrorAppCallPathInvalid: the path is not a plain absolute path
	// ({reason}: an encoded slash or backslash, an empty, "." or ".."
	// segment, or no target name).
	ErrorAppCallPathInvalid = "APP_CALL_PATH_INVALID"
	// ErrorAppCallLoop: the call has passed through {depth} forwards, the
	// most a call may ({max}).
	ErrorAppCallLoop = "APP_CALL_LOOP"
	// ErrorAppCallBusy: the caller has {limit} calls in flight already;
	// retry shortly.
	ErrorAppCallBusy = "APP_CALL_BUSY"
	// ErrorAppCallBodyTooLarge: the request body is larger than {limit}
	// bytes.
	ErrorAppCallBodyTooLarge = "APP_CALL_BODY_TOO_LARGE"
	// ErrorAppCallUnavailable: the target's node cannot be reached right
	// now (its data lane is reconnecting); retry shortly.
	ErrorAppCallUnavailable = "APP_CALL_UNAVAILABLE"
	// ErrorAppCallUpstreamFailed: instance {name} did not answer the call
	// (its web port refused or dropped the connection).
	ErrorAppCallUpstreamFailed = "APP_CALL_UPSTREAM_FAILED"
	// ErrorAppCallUpstreamTimeout: instance {name} sent no response header
	// within {seconds} seconds.
	ErrorAppCallUpstreamTimeout = "APP_CALL_UPSTREAM_TIMEOUT"
	// ErrorAppPageNotFound: instance {name} has no page {page}.
	ErrorAppPageNotFound = "APP_PAGE_NOT_FOUND"
	// ErrorAppPageParamsInvalid: the page's parameters have {count}
	// problems; the response lists each under "problems" with its path
	// (params.NAME) and its appspec code (APP_PARAM_*).
	ErrorAppPageParamsInvalid = "APP_PAGE_PARAMS_INVALID"
)
