// The apps' shared Go code: the identity header verifier and the result file
// writer (runkit), and test helpers that hold an app's compose file to the
// platform's own reader (apptest, appspec). The module is not tagged yet:
// apps use it through a replace directive (the arrangement the platform uses
// for its own extension API module) until it is.
module gpuworks.ai/app-references/sdk/go

go @GO_VERSION@

require gopkg.in/yaml.v3 @YAML_VERSION@
