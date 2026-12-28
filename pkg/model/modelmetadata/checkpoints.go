package modelmetadata

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"
)

func parseTransformers(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	var cfg struct {
		Architectures []string `json:"architectures"`
		ModelType     string   `json:"model_type"`
		Class         string   `json:"_class_name"`
	}
	ok, err := readJSON(ctx, files, path.Join(in.Path, "config.json"), &cfg)
	if err != nil {
		return RuleResult{}, err
	}
	if !ok {
		items, err := files.ReadDir(ctx, in.Path)
		if err != nil {
			return RuleResult{}, metadataError(in.Path, err)
		}
		if len(checkpointIndexes(in.Path, items)) > 0 || len(checkpointWeights(in.Path, items)) > 0 {
			return unrecognized(path.Join(in.Path, "config.json"), "checkpoint files are present, but the Transformers model configuration is absent"), nil
		}
		return RuleResult{}, nil
	}
	// A Diffusers component's config is not a Transformers model contract.
	if cfg.Class != "" && len(cfg.Architectures) == 0 && cfg.ModelType == "" {
		return unrecognized(path.Join(in.Path, "config.json"), "configuration describes a Diffusers component, not an independent Transformers model"), nil
	}
	if len(cfg.Architectures) == 0 && cfg.ModelType == "" {
		return unrecognized(path.Join(in.Path, "config.json"), "Transformers identity is absent: neither model_type nor architectures is declared"), nil
	}
	entry, issues, err := checkpoint(ctx, in.Path, "transformers", files)
	if err != nil {
		return RuleResult{}, err
	}
	if len(entry.Files) == 0 {
		return unrecognized(path.Join(in.Path, "config.json"), "Transformers configuration was read, but no supported checkpoint weights or index were found in this directory"), nil
	}
	return RuleResult{Entries: []Entry{entry}, Issues: issues}, nil
}

func componentWeightName(filename string, names []string) bool {
	for _, name := range names {
		ext := path.Ext(name)
		stem, ok := strings.CutSuffix(filename, ext)
		if !ok {
			continue
		}
		suffix, ok := strings.CutPrefix(stem, strings.TrimSuffix(name, ext))
		if ok && (suffix == "" || strings.HasPrefix(suffix, "-") || strings.HasPrefix(suffix, ".")) {
			return true
		}
	}
	return false
}

// A loose weight file is only evidence when the component has no index.
func looseComponentCheckpoint(ctx context.Context, dir string, files FileView, names []string, items []FileInfo) (Entry, []Issue, error) {
	var standard, variants []string
	for _, f := range items {
		if f.IsDir || !componentWeightName(f.Name, names) {
			continue
		}
		name := path.Join(dir, f.Name)
		if strings.Contains(strings.TrimSuffix(f.Name, path.Ext(f.Name)), ".") {
			variants = append(variants, name)
		} else {
			standard = append(standard, name)
		}
	}
	var e Entry
	var err error
	selected := standard
	if len(selected) == 0 {
		selected = variants
	}
	e.Files, err = unindexedCheckpointFiles(selected)
	if err != nil {
		return e, nil, err
	}
	issues, err := checkRequired(ctx, &e, files)
	if len(standard) == 0 && len(variants) > 0 {
		issues = append(issues, Issue{Path: dir, Code: CheckUnverifiedComponent, Detail: "non-standard component weights"})
	}
	return e, issues, err
}

func checkRequired(ctx context.Context, e *Entry, files FileView) ([]Issue, error) {
	var issues []Issue
	for _, name := range e.Files {
		err := requiredFileError(ctx, files, name)
		if err == nil {
			continue
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return issues, err
		}
		e.Incomplete = true
		if errors.Is(err, fs.ErrNotExist) {
			e.Missing = append(e.Missing, name)
		} else {
			issues = append(issues, issue(name, "metadata_unreadable", err))
		}
	}
	return issues, nil
}

func parseMistral(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	var params map[string]json.RawMessage
	ok, err := readJSON(ctx, files, path.Join(in.Path, "params.json"), &params)
	if err != nil {
		return RuleResult{}, err
	}
	if !ok {
		items, err := files.ReadDir(ctx, in.Path)
		if err != nil {
			return RuleResult{}, metadataError(in.Path, err)
		}
		if hasName(items, "tekken.json") {
			return unrecognized(path.Join(in.Path, "params.json"), "Mistral tokenizer is present, but model parameters are absent"), nil
		}
		return RuleResult{}, nil
	}
	if len(params) == 0 {
		return unrecognized(path.Join(in.Path, "params.json"), "Mistral model parameters are empty"), nil
	}
	if err := requiredFileError(ctx, files, path.Join(in.Path, "tekken.json")); err != nil {
		return unrecognized(path.Join(in.Path, "tekken.json"), "Mistral tokenizer: "+err.Error()), nil //nolint:nilerr // An unavailable tokenizer is returned as an unrecognized-model result.
	}
	items, err := files.ReadDir(ctx, in.Path)
	if err != nil {
		return RuleResult{}, err
	}
	e := Entry{Path: in.Path, Format: "mistral", Supersedes: []string{"transformers"}}
	for _, item := range items {
		if !item.IsDir && strings.HasPrefix(item.Name, "consolidated") && strings.HasSuffix(item.Name, ".safetensors") {
			e.Files = append(e.Files, path.Join(in.Path, item.Name))
		}
	}
	if len(e.Files) == 0 {
		return unrecognized(in.Path, "Mistral configuration was read, but no consolidated*.safetensors weights were found in this directory"), nil
	}
	issues, err := checkRequired(ctx, &e, files)
	return RuleResult{Entries: []Entry{e}, Issues: issues}, err
}

func parseAdapter(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	var cfg struct {
		PEFTType string `json:"peft_type"`
		Base     string `json:"base_model_name_or_path"`
	}
	ok, err := readJSON(ctx, files, path.Join(in.Path, "adapter_config.json"), &cfg)
	if err != nil || !ok {
		return RuleResult{}, err
	}
	if cfg.PEFTType == "" {
		return unrecognized(path.Join(in.Path, "adapter_config.json"), "adapter identity is absent: peft_type is not declared"), nil
	}
	return RuleResult{Components: []Reference{{Path: in.Path, Role: "adapter", Repository: cfg.Base, Source: "adapter_config.json"}}}, nil
}

func parseModelScope(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	var cfg struct {
		Task  string                     `json:"task"`
		Model map[string]json.RawMessage `json:"model"`
	}
	ok, err := readJSON(ctx, files, path.Join(in.Path, "configuration.json"), &cfg)
	if err != nil || !ok {
		return RuleResult{}, err
	}
	if cfg.Task == "" || len(cfg.Model) == 0 {
		return unrecognized(path.Join(in.Path, "configuration.json"), "ModelScope identity requires both a task and a non-empty model definition"), nil
	}
	e, issues, err := checkpoint(ctx, in.Path, "modelscope", files)
	if err != nil {
		return RuleResult{}, err
	}
	if len(e.Files) == 0 && exists(ctx, files, path.Join(in.Path, "pytorch_model.pt")) {
		e.Files = []string{path.Join(in.Path, "pytorch_model.pt")}
	}
	if len(e.Files) == 0 {
		return unrecognized(path.Join(in.Path, "configuration.json"), "ModelScope configuration was read, but no supported checkpoint weights or index were found in this directory"), nil
	}
	e.Supersedes = []string{"transformers"}
	return RuleResult{Entries: []Entry{e}, Issues: issues}, nil
}
