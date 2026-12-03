// The EvalScope app is Python and TypeScript; its only Go is the test that
// holds compose.yaml to the platform's reader.
module gpuworks.ai/apps/evalscope

go @GO_VERSION@

require gpuworks.ai/apps/sdk/go v0.0.0

require gopkg.in/yaml.v3 @YAML_VERSION@ // indirect

// The sdk is not tagged yet; see acceptance/go.mod.
replace gpuworks.ai/apps/sdk/go => ../sdk/go
