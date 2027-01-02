package modelmetadata

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
)

// parseSkyCUA recognizes a SkyCUA dual-speed bundle directory (such as
// Accio-Lab/SkyCUA-27B). Its root config.json declares "model_type": "skycua"
// and optionally a "files" manifest, while the weights live in two owned
// subdirectories: backbone/ (a Transformers VLM checkpoint) and policy/ (the
// dual-speed policy config and safetensors).
func parseSkyCUA(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	configPath := path.Join(in.Path, "config.json")
	var cfg struct {
		ModelType string                     `json:"model_type"`
		Files     map[string]json.RawMessage `json:"files"`
	}
	ok, err := readJSON(ctx, files, configPath, &cfg)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return RuleResult{}, err
		}
		// Leave malformed root config.json reporting to parseTransformers.
		return RuleResult{}, nil
	}
	if !ok || cfg.ModelType != "skycua" {
		return RuleResult{}, nil
	}

	entry := Entry{
		Path:        in.Path,
		Format:      "skycua",
		Independent: true,
		Supersedes:  []string{"transformers", "modelscope"},
	}
	result := RuleResult{Repository: true}

	for _, comp := range []struct {
		dir   string
		class string
	}{
		{dir: "backbone", class: "SkyCUABackbone"},
		{dir: "policy", class: "SkyCUAPolicy"},
	} {
		dir := path.Join(in.Path, comp.dir)
		result.Components = append(result.Components, Reference{
			Path:   dir,
			Role:   "component",
			Source: configPath,
		})
		contract := componentContract{
			config:         "config.json",
			requireWeights: true,
			weightNames:    transformersWeights,
		}
		if err := validateComponent(ctx, files, dir, comp.class, contract, true, &entry, &result); err != nil {
			return RuleResult{}, err
		}
	}

	if len(cfg.Files) > 0 {
		names := make([]string, 0, len(cfg.Files))
		for name := range cfg.Files {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, rel := range names {
			target, err := childPath(in.Path, rel)
			if err != nil || target == in.Path {
				entry.Incomplete = true
				result.Issues = append(result.Issues, Issue{
					Path:   configPath,
					Code:   "invalid_metadata",
					Detail: "invalid SkyCUA manifest file path " + rel,
				})
				continue
			}
			err = requiredFileError(ctx, files, target)
			switch {
			case err == nil:
				if !slices.Contains(entry.Files, target) {
					entry.Files = append(entry.Files, target)
				}
			case errors.Is(err, fs.ErrNotExist):
				entry.Incomplete = true
				if !slices.Contains(entry.Missing, target) {
					entry.Missing = append(entry.Missing, target)
				}
			case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
				return RuleResult{}, err
			default:
				if err := componentReadError(target, err, &entry, &result); err != nil {
					return RuleResult{}, err
				}
			}
		}
	}

	result.setCompositeEntry(entry, false)
	return result, nil
}
