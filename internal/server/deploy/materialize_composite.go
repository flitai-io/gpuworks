package deploy

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

const (
	sourceExtraArgs    = "extra_args"
	sourceTemplateArgs = "template_args"
)

// CompositeFlagParam records a dictionary key currently governed by a composite
// flag kept verbatim in extra_args or template_args (such as vLLM's
// --speculative-config or an opaque --kv-transfer-config). The deploy form
// renders this server-derived ownership instead of parsing argument text itself.
type CompositeFlagParam struct {
	Key    string `json:"key"`
	Flag   string `json:"flag"`
	Value  string `json:"value,omitempty"`
	Source string `json:"source"`
}

// CompositeFlagParams reports the dictionary keys governed by active composite
// flags kept whole in templateArgs or extraArgs. When both layers carry the
// same composite flag, extra_args wins, matching residualLayers.
func CompositeFlagParams(engine string, templateArgs, extraArgs []string) ([]CompositeFlagParam, error) {
	if len(templateArgs) == 0 && len(extraArgs) == 0 {
		return nil, nil
	}
	adapter, err := SelectEngine(engine)
	if err != nil {
		return nil, err
	}
	var templateResidual, userResidual []string
	if len(templateArgs) > 0 {
		if _, _, templateResidual, _, err = reverseArgs(adapter.Name(), templateArgs); err != nil {
			return nil, err
		}
	}
	if len(extraArgs) > 0 {
		if _, _, userResidual, _, err = reverseArgs(adapter.Name(), extraArgs); err != nil {
			return nil, err
		}
	}
	return compositeFlagParamsFromResiduals(adapter.Name(), templateResidual, userResidual), nil
}

// compositeFlagParamsFromResiduals computes active composite-flag ownership
// directly from already-separated residual slices.
func compositeFlagParamsFromResiduals(engine string, templateResidual, userResidual []string) []CompositeFlagParam {
	templateFlags := residualCompositeFlags(engine, templateResidual)
	userFlags := residualCompositeFlags(engine, userResidual)
	if len(templateFlags) == 0 && len(userFlags) == 0 {
		return nil
	}
	type owner struct {
		value  string
		source string
	}
	active := make(map[string]owner, len(templateFlags)+len(userFlags))
	for flag, value := range templateFlags {
		active[flag] = owner{value: value, source: sourceTemplateArgs}
	}
	for flag, value := range userFlags {
		active[flag] = owner{value: value, source: sourceExtraArgs}
	}
	byFlag := flagIndex(engine)
	byKey := make(map[string]CompositeFlagParam)
	for _, flag := range slices.Sorted(maps.Keys(active)) {
		info := active[flag]
		for _, entry := range byFlag[flag] {
			byKey[entry.spec.Key] = CompositeFlagParam{
				Key:    entry.spec.Key,
				Flag:   flag,
				Value:  info.value,
				Source: info.source,
			}
		}
	}
	out := make([]CompositeFlagParam, 0, len(byKey))
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		out = append(out, byKey[key])
	}
	return out
}

// checkCompositeFlagConflicts rejects a request that both states a composite
// flag in extra_args (kept whole in userResidual) and states one of the
// dictionary keys that flag owns in quick_params (or keeps it in Base on edit).
// Without this check the user residual would silently block flag emission in
// the engine adapter while quick_params stored the form values.
func checkCompositeFlagConflicts(engine string, params map[string]engineParam, explicit, base map[string]any, unset map[string]struct{}, userResidual []string) error {
	userComposite := residualCompositeFlags(engine, userResidual)
	if len(userComposite) == 0 {
		return nil
	}
	byFlag := flagIndex(engine)
	for _, flag := range slices.Sorted(maps.Keys(userComposite)) {
		extraValue := userComposite[flag]
		keys := compositeFlagKeys(byFlag[flag])
		for _, key := range keys {
			if _, disabled := unset[key]; disabled {
				continue
			}
			fieldValue, stated := explicit[key]
			if !stated {
				fieldValue, stated = base[key]
			}
			if !stated {
				continue
			}
			return messages.NewProductError(ErrorLaunchConfigConflict,
				fmt.Sprintf("%s is set to %v in the form and %s is set to %v in extra_args", key, fieldValue, flag, extraValue),
				map[string]any{
					"key":         key,
					"flag":        flag,
					"field_value": wireValue(params[key], fieldValue),
					"extra_value": extraValue,
				})
		}
	}
	return nil
}

func compositeFlagKeys(entries []flagEntry) []string {
	keys := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if _, ok := seen[entry.spec.Key]; ok {
			continue
		}
		seen[entry.spec.Key] = struct{}{}
		keys = append(keys, entry.spec.Key)
	}
	sort.Strings(keys)
	return keys
}

// residualCompositeFlags extracts canonical composite flags (shared by more than
// one dictionary key) and their raw values from a residual argv slice.
func residualCompositeFlags(engine string, args []string) map[string]string {
	if len(args) == 0 {
		return nil
	}
	byFlag := flagIndex(engine)
	var found map[string]string
	for index := 0; index < len(args); index++ {
		rawFlag, inline, hasInline := splitInlineFlag(args[index])
		flag := normalizeLongFlag(rawFlag)
		if len(byFlag[flag]) < 2 {
			continue
		}
		value := ""
		if hasInline {
			value = unquoteArgument(inline)
		} else if index+1 < len(args) && !strings.HasPrefix(args[index+1], "--") {
			index++
			value = unquoteArgument(args[index])
		}
		if found == nil {
			found = make(map[string]string)
		}
		found[flag] = value
	}
	return found
}

func normalizeLongFlag(flag string) string {
	if strings.HasPrefix(flag, "--") {
		return normalizeFlagSpelling(flag)
	}
	return flag
}
