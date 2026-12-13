package appspec

// Problem codes. Each is defined once here and referenced by its constant;
// Problem.Params carries the values a message is built from.
const (
	// The file as YAML.
	CodeYAMLInvalid       = "APP_YAML_INVALID"       // detail: the YAML parser's report
	CodeFileEmpty         = "APP_FILE_EMPTY"         //
	CodeMultipleDocuments = "APP_MULTIPLE_DOCUMENTS" //
	CodeWrongType         = "APP_WRONG_TYPE"         // want: mapping, list, value, boolean, integer, number
	CodeAnchorUnsupported = "APP_ANCHOR_UNSUPPORTED" //
	CodeKeyInvalid        = "APP_KEY_INVALID"        // a merge key or a key that is not plain text
	CodeKeyDuplicate      = "APP_KEY_DUPLICATE"      // key
	CodeFieldRequired     = "APP_FIELD_REQUIRED"     // field

	// Keys outside the accepted subset.
	CodeKeyUnsupported      = "APP_KEY_UNSUPPORTED"       // key: a compose key the format does not take
	CodeExtensionKeyUnknown = "APP_EXTENSION_KEY_UNKNOWN" // key, allowed: a key inside x-gpuworks

	// Top level.
	CodeNameInvalid         = "APP_NAME_INVALID"          // name
	CodeSchemaUnsupported   = "APP_SCHEMA_UNSUPPORTED"    // schema, want
	CodeTextIncomplete      = "APP_TEXT_INCOMPLETE"       // field: needs both en and zh
	CodeTextLanguage        = "APP_TEXT_LANGUAGE"         // language
	CodeVariableForbidden   = "APP_VARIABLE_FORBIDDEN"    // variable: in a value the platform does not interpolate
	CodeImageInvalid        = "APP_IMAGE_INVALID"         // image
	CodeImageSourceMismatch = "APP_IMAGE_SOURCE_MISMATCH" // source, image: a source in a service image's repository with another tag or digest
	CodeDataPrefer          = "APP_DATA_PREFER"           // prefer
	CodeDataMissing         = "APP_DATA_MISSING"          // volumes bind data but x-gpuworks.data is absent
	CodeDataUnused          = "APP_DATA_UNUSED"           // x-gpuworks.data without a volume
	CodeDataDowngrade       = "APP_DATA_DOWNGRADE"        // downgrade: neither allowed nor refused
	CodeVersionInvalid      = "APP_VERSION_INVALID"       // version, reason: not a semantic version
	CodeRequiresPlatform    = "APP_REQUIRES_PLATFORM"     // requires, reason: not a platform requirement

	// Services.
	CodeServicesMissing    = "APP_SERVICES_MISSING"     //
	CodeServiceNameInvalid = "APP_SERVICE_NAME_INVALID" // service
	CodeResidentExtra      = "APP_RESIDENT_EXTRA"       // service, first: a second resident service
	CodeProfilesWithoutJob = "APP_PROFILES_WITHOUT_JOB" // service
	CodeJobWithoutProfiles = "APP_JOB_WITHOUT_PROFILES" // service
	CodeProfilesInvalid    = "APP_PROFILES_INVALID"     //
	CodePortsNotResident   = "APP_PORTS_NOT_RESIDENT"   // service
	CodePortsWithoutWeb    = "APP_PORTS_WITHOUT_WEB"    // service
	CodePortsShape         = "APP_PORTS_SHAPE"          // the one accepted mapping is not what is written
	CodeDevicesOnResident  = "APP_DEVICES_ON_RESIDENT"  // key
	CodeDeployUnsupported  = "APP_DEPLOY_UNSUPPORTED"   // key: deploy content other than device reservations
	CodeResidentOnly       = "APP_RESIDENT_ONLY"        // field: an x-gpuworks capability of the resident service only

	// Service fields.
	CodeCommandEmpty         = "APP_COMMAND_EMPTY"          // field
	CodeCommandQuote         = "APP_COMMAND_QUOTE"          // field: unterminated quote
	CodeCommandBackslash     = "APP_COMMAND_BACKSLASH"      // field: trailing backslash
	CodeCommandShellOperator = "APP_COMMAND_SHELL_OPERATOR" // field, operator
	CodeCommandParam         = "APP_COMMAND_PARAM"          // field, variable: a job parameter in a string command
	CodeCommandDefault       = "APP_COMMAND_DEFAULT"        // field, variable: a default that splits differently
	CodeEnvNameInvalid       = "APP_ENV_NAME_INVALID"       // name
	CodeEnvReserved          = "APP_ENV_RESERVED"           // name
	CodeEnvDuplicate         = "APP_ENV_DUPLICATE"          // name
	CodeEnvValueMissing      = "APP_ENV_VALUE_MISSING"      // name
	CodeVolumeSyntax         = "APP_VOLUME_SYNTAX"          //
	CodeVolumeSource         = "APP_VOLUME_SOURCE"          // source
	CodeVolumeTarget         = "APP_VOLUME_TARGET"          // target
	CodeVolumeMode           = "APP_VOLUME_MODE"            // mode
	CodeVolumeDuplicate      = "APP_VOLUME_DUPLICATE"       // target
	CodeVolumeLabelTarget    = "APP_VOLUME_LABEL_TARGET"    // target
	CodeVolumeLabelsEmpty    = "APP_VOLUME_LABELS_EMPTY"    //
	CodeHealthPath           = "APP_HEALTH_PATH"            // path
	CodeViewsCount           = "APP_VIEWS_COUNT"            // count, min, max
	CodeViewKey              = "APP_VIEW_KEY"               // key
	CodeViewKeyDuplicate     = "APP_VIEW_KEY_DUPLICATE"     // key
	CodeViewPath             = "APP_VIEW_PATH"              // path, reason
	CodeSandboxUnsupported   = "APP_SANDBOX_UNSUPPORTED"    // sandbox

	// The platform APIs a service uses (x-gpuworks.platform).
	CodePlatformEmpty           = "APP_PLATFORM_EMPTY"            //
	CodePlatformMemberUnknown   = "APP_PLATFORM_MEMBER_UNKNOWN"   // member, allowed
	CodePlatformMemberDuplicate = "APP_PLATFORM_MEMBER_DUPLICATE" // member

	// What an app offers other apps (x-gpuworks.api, x-gpuworks.web.pages).
	CodeAPICount          = "APP_API_COUNT"           // count, max
	CodeAPIName           = "APP_API_NAME"            // name
	CodeAPINameDuplicate  = "APP_API_NAME_DUPLICATE"  // name
	CodeAPIPath           = "APP_API_PATH"            // path, reason
	CodeAPIPathOverlap    = "APP_API_PATH_OVERLAP"    // path, other: one prefix covers the other
	CodeAPIMethod         = "APP_API_METHOD"          // method: unknown, repeated, or none listed
	CodeAPIWithoutWeb     = "APP_API_WITHOUT_WEB"     // service: api needs x-gpuworks.web
	CodePagesCount        = "APP_PAGES_COUNT"         // count, max
	CodePageKey           = "APP_PAGE_KEY"            // key
	CodePageKeyDuplicate  = "APP_PAGE_KEY_DUPLICATE"  // key
	CodePagePath          = "APP_PAGE_PATH"           // path, reason
	CodePageParamsCount   = "APP_PAGE_PARAMS_COUNT"   // count, max
	CodePageParamName     = "APP_PAGE_PARAM_NAME"     // param
	CodePageParamReserved = "APP_PAGE_PARAM_RESERVED" // param: lang or gpuworks_*

	// Jobs.
	CodeGPUsMin             = "APP_GPUS_MIN"                   // min
	CodeGPUsShared          = "APP_GPUS_SHARED"                // exclusive: false is not supported
	CodeGPUsVendor          = "APP_GPUS_VENDOR"                // vendor, reason (unknown, duplicate, empty), known
	CodeGPUsMemory          = "APP_GPUS_MEMORY"                // value: min_memory_gib below 0
	CodeNetworkUnsupported  = "APP_NETWORK_UNSUPPORTED"        // network
	CodeParamName           = "APP_PARAM_NAME"                 // param
	CodeParamNameReserved   = "APP_PARAM_NAME_RESERVED"        // param
	CodeParamDuplicate      = "APP_PARAM_DUPLICATE"            // param
	CodeParamType           = "APP_PARAM_TYPE"                 // param, type
	CodeParamDefault        = "APP_PARAM_DEFAULT"              // param, type, value: the default does not parse
	CodeParamDefaultRange   = "APP_PARAM_DEFAULT_RANGE"        // param, value, min, max
	CodeParamRangeType      = "APP_PARAM_RANGE_TYPE"           // param, type: min or max on a non-numeric type
	CodeParamRangeInvalid   = "APP_PARAM_RANGE_INVALID"        // param, min, max
	CodeParamOptionsMissing = "APP_PARAM_OPTIONS_MISSING"      // param
	CodeParamOptionsType    = "APP_PARAM_OPTIONS_TYPE"         // param, type: options on a type other than enum
	CodeParamOptionDup      = "APP_PARAM_OPTION_DUPLICATE"     // param, option
	CodeParamDefaultOption  = "APP_PARAM_DEFAULT_OPTION"       // param, value: an enum default outside its options
	CodeParamUnreferenced   = "APP_PARAM_UNREFERENCED"         // param, service
	CodeParamDefaultDiffers = "APP_PARAM_DEFAULT_DIFFERS"      // param, declared, written
	CodeParamRefNoDefault   = "APP_PARAM_REFERENCE_NO_DEFAULT" // param, declared
	CodeParamNameRank       = "APP_PARAM_NAME_RANK_VARIABLE"   // param: a name the platform's rank variables use
	CodeResultPageUnknown   = "APP_JOB_RESULT_PAGE_UNKNOWN"    // job, page: not a page of the resident service's web.pages
	CodeResultPageParams    = "APP_JOB_RESULT_PAGE_PARAMS"     // job, page: the page does not take exactly one required string parameter
	CodeCancelGraceRange    = "APP_JOB_CANCEL_GRACE_RANGE"     // value, min, max: cancel_grace_seconds outside 1..3600
	CodeParamModelField     = "APP_PARAM_MODEL_FIELD"          // param, field: a model parameter takes no default, min, max or options
	CodeParamModelVariable  = "APP_PARAM_MODEL_VARIABLE"       // param, variable: another parameter takes a name a model parameter derives
	CodeParamModelPage      = "APP_PARAM_MODEL_PAGE"           // param: a page's parameter cannot be of type model

	// Multi-node jobs.
	CodeNodesMin               = "APP_NODES_MIN"                 // min: below 1
	CodeNodesMax               = "APP_NODES_MAX"                 // max, limit: above the most nodes a job may span
	CodeNodesRange             = "APP_NODES_RANGE"               // min, max: max below min
	CodeNodesNeedHostNetwork   = "APP_NODES_NEED_HOST_NETWORK"   //
	CodeRankVariableSingleNode = "APP_RANK_VARIABLE_SINGLE_NODE" // variable, service: a rank variable outside a multi-node job
	CodeRankDefault            = "APP_RANK_DEFAULT"              // variable, want, written: NNODES or NODE_RANK with a default that is not a one-node run

	// Shared memory.
	CodeShmSizeInvalid = "APP_SHM_SIZE_INVALID" // value: not a compose size
	CodeShmSizeRange   = "APP_SHM_SIZE_RANGE"   // value, max: zero, or above the limit

	// Variables.
	CodeInterpolationInvalid     = "APP_INTERPOLATION_INVALID"     // at
	CodeInterpolationUnsupported = "APP_INTERPOLATION_UNSUPPORTED" // form
	CodePlatformVariableUnknown  = "APP_PLATFORM_VARIABLE_UNKNOWN" // variable
	CodePlatformDefaultMissing   = "APP_PLATFORM_DEFAULT_MISSING"  // variable
	CodePlatformDefaultDiffers   = "APP_PLATFORM_DEFAULT_DIFFERS"  // variable, first, written
	CodeVariableNeedsCapability  = "APP_VARIABLE_NEEDS_CAPABILITY" // variable, capability
	CodeDataVariablePlacement    = "APP_DATA_VARIABLE_PLACEMENT"   // variable: a data directory outside a volume source
	CodeVariableUndeclared       = "APP_VARIABLE_UNDECLARED"       // variable, service
	CodeVariableInResident       = "APP_VARIABLE_IN_RESIDENT"      // variable, service

	// Resolve.
	CodeServiceUnknown       = "APP_SERVICE_UNKNOWN"        // service
	CodeParamUnknown         = "APP_PARAM_UNKNOWN"          // param
	CodeParamRequired        = "APP_PARAM_REQUIRED"         // param
	CodeParamValue           = "APP_PARAM_VALUE"            // param, type, value
	CodeParamValueRange      = "APP_PARAM_VALUE_RANGE"      // param, value, min, max
	CodeParamValueOption     = "APP_PARAM_VALUE_OPTION"     // param, value
	CodePlatformValueMissing = "APP_PLATFORM_VALUE_MISSING" // variable
)
