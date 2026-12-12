module gpuworks.ai/app-references/acceptance

go @GO_VERSION@

require gpuworks.ai/app-references/sdk/go v0.0.0

require gopkg.in/yaml.v3 @YAML_VERSION@ // indirect

// The sdk is not tagged yet, so the app builds against the copy in this
// repository (the arrangement the platform uses for its own extension API
// module until that is tagged). Drop the replace and require a tagged version
// once sdk/go is released.
replace gpuworks.ai/app-references/sdk/go => ../sdk/go
