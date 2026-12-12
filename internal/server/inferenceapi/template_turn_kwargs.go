package inferenceapi

import "maps"

// WithoutUserTurnKwargs removes the declaration and its paired defaults from
// operations copied from a template to the shared model. It updates the
// freshly decoded contract's Operations slice in place.
func WithoutUserTurnKwargs(contract Contract) Contract {
	for i, op := range contract.Operations {
		if op.UserTurnKwargs == nil {
			continue
		}
		defaults := maps.Clone(chatTemplateDefaults(op))
		for _, field := range op.UserTurnKwargs.Fields {
			delete(defaults, field)
		}
		op = withChatTemplateDefaults(op, defaults)
		op.UserTurnKwargs = nil
		contract.Operations[i] = op
	}
	return contract
}

// WithTemplateUserTurnKwargs applies the selected runner's per-turn contract to
// existing operations. The model still controls which operations are offered.
// It updates the freshly decoded contract's Operations slice in place.
func WithTemplateUserTurnKwargs(contract, template Contract) Contract {
	contract = WithoutUserTurnKwargs(contract)
	for _, declared := range template.Operations {
		if declared.UserTurnKwargs == nil {
			continue
		}
		for i, op := range contract.Operations {
			if op.Type != declared.Type {
				continue
			}
			defaults := map[string]any{}
			maps.Copy(defaults, chatTemplateDefaults(op))
			delete(defaults, declared.UserTurnKwargs.List)
			for _, field := range declared.UserTurnKwargs.Fields {
				defaults[field] = chatTemplateDefaults(declared)[field]
			}
			op = withChatTemplateDefaults(op, defaults)
			op.UserTurnKwargs = declared.UserTurnKwargs
			contract.Operations[i] = op
		}
	}
	return contract
}

func chatTemplateDefaults(op Operation) map[string]any {
	defaults, _ := op.RequestDefaults["chat_template_kwargs"].(map[string]any)
	return defaults
}

func withChatTemplateDefaults(op Operation, kwargs map[string]any) Operation {
	defaults := make(map[string]any, len(op.RequestDefaults)+1)
	maps.Copy(defaults, op.RequestDefaults)
	if len(kwargs) == 0 {
		delete(defaults, "chat_template_kwargs")
	} else {
		defaults["chat_template_kwargs"] = kwargs
	}
	op.RequestDefaults = defaults
	return op
}
