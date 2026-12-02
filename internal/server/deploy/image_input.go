package deploy

const limitMMPerPromptFlag = "--limit-mm-per-prompt"

// VLLMImageInputDisabled reads the last limit from the serving command.
// A missing limit needs no dictionary lookup or JSON decoding.
func VLLMImageInputDisabled(args []string) bool {
	raw, ok := LaunchFlag(args, limitMMPerPromptFlag)
	if !ok {
		return false
	}
	params, _, err := ReverseArgs(EngineVLLM, []string{limitMMPerPromptFlag, raw})
	if err != nil {
		return false
	}
	limits, _ := params["limit_mm_per_prompt"].(map[string]any)
	image := limits["image"]
	if options, ok := image.(map[string]any); ok {
		image = options["count"]
	}
	count, ok := image.(float64)
	return ok && count == 0
}
