package modelmetadata

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// The library chooses which export to check. Class-specific file
// expectations are advisory for registration.
type componentContract struct {
	config         string
	weightNames    []string
	requireWeights bool
	// Any one complete set satisfies non-weight assets (e.g. fast/slow tokenizers).
	fileSets [][]string
}

var (
	transformersWeights = []string{"model.safetensors", "pytorch_model.bin"}
	diffusersWeights    = []string{"diffusion_pytorch_model.safetensors", "diffusion_pytorch_model.bin"}
)

func sentenceTransformerContract(class string) (componentContract, bool) {
	c := componentContract{weightNames: transformersWeights}
	switch class {
	case "Normalize":
		return componentContract{}, true // save() writes no files.
	case "Transformer", "Dense":
		c.config, c.requireWeights = "config.json", true
	case "Pooling", "LogitScore":
		c.config = "config.json"
	default:
		return c, false
	}
	return c, true
}

func diffusersComponentContract(library, class string) (componentContract, bool) {
	var c componentContract
	switch library {
	case "diffusers":
		c.weightNames = diffusersWeights
		switch {
		case strings.HasSuffix(class, "Scheduler"):
			c.config = "scheduler_config.json"
		case strings.Contains(class, "Model") || strings.HasPrefix(class, "Autoencoder") || strings.HasPrefix(class, "UNet"):
			c.config, c.requireWeights = "config.json", true
		default:
			return c, false
		}
	case "transformers":
		c.weightNames = transformersWeights
		switch class {
		case "CLIPTokenizer":
			c.fileSets = [][]string{{"vocab.json", "merges.txt"}}
		case "CLIPTokenizerFast":
			c.fileSets = [][]string{{"tokenizer.json"}, {"vocab.json", "merges.txt"}}
		case "T5Tokenizer":
			c.fileSets = [][]string{{"spiece.model"}}
		case "T5TokenizerFast":
			c.fileSets = [][]string{{"tokenizer.json"}, {"spiece.model"}}
		case "CLIPImageProcessor", "CLIPFeatureExtractor":
			c.config = "preprocessor_config.json"
		default:
			if !strings.Contains(class, "Model") {
				return c, false
			}
			c.config, c.requireWeights = "config.json", true
		}
	default:
		return c, false
	}
	return c, true
}

// Finish the entry after all components have been checked. Until here,
// Incomplete only records failures of the model's own declarations or I/O.
// Keep the stricter result for deletion, including on an older server.
func (r *RuleResult) setCompositeEntry(e Entry, unfamiliarSettings bool) {
	if unfamiliarSettings || len(e.ContractMissing) > 0 || slices.ContainsFunc(r.Issues, func(i Issue) bool { return i.Code == CheckUnverifiedComponent }) {
		e.DeclaredFilesPresent = !e.Incomplete
		e.Incomplete = true
	}
	r.Entries = []Entry{e}
}

func validateComponent(ctx context.Context, files FileView, dir, class string, contract componentContract, known bool, entry *Entry, result *RuleResult) error {
	if !known {
		result.Issues = append(result.Issues, Issue{Path: dir, Code: CheckUnverifiedComponent, Detail: "no local validation contract is available for component class " + class})
		return checkComponentWeights(ctx, files, dir, contract, entry, result)
	}
	if contract.config == "" && len(contract.weightNames) == 0 && len(contract.fileSets) == 0 {
		return nil
	}
	info, err := files.Stat(ctx, dir)
	if err != nil {
		return componentReadError(dir, err, entry, result)
	}
	if !info.IsDir {
		return componentReadError(dir, fs.ErrInvalid, entry, result)
	}
	if contract.config != "" {
		name := path.Join(dir, contract.config)
		var config map[string]json.RawMessage
		ok, err := readJSON(ctx, files, name, &config)
		if err != nil {
			if err := componentReadError(name, err, entry, result); err != nil {
				return err
			}
		} else if !ok {
			contractMissing(entry, name)
		}
	}
	if len(contract.fileSets) > 0 {
		if err := validateComponentFileSets(ctx, files, dir, contract.fileSets, entry, result); err != nil {
			return err
		}
	}
	return checkComponentWeights(ctx, files, dir, contract, entry, result)
}

// Prefer the library's own export even if the Python class is unfamiliar.
// A training checkpoint or an adapter is not a component weight index.
func componentIndexes(dir string, items []FileInfo, names []string) ([]string, bool) {
	for _, name := range names {
		if hasName(items, name+".index.json") {
			return []string{path.Join(dir, name+".index.json")}, true
		}
	}
	var candidates, variants []FileInfo
	hasOwnExport := false
	for _, item := range items {
		if item.IsDir {
			continue
		}
		if componentWeightName(item.Name, names) {
			hasOwnExport = true
		}
		weight, ok := strings.CutSuffix(item.Name, ".index.json")
		if !ok {
			continue
		}
		base, _, _ := strings.Cut(weight, ".")
		switch base {
		case "optimizer", "adapter_model":
			continue
		}
		if componentWeightName(weight, names) {
			variants = append(variants, item)
		}
		candidates = append(candidates, item)
	}
	// Choose the library before applying the generic checkpoint preferences.
	if len(variants) > 0 {
		return checkpointIndexes(dir, variants), false
	}
	// The other library's index is unrelated when this export is
	// present. With no such evidence, a new layout may use that very index.
	if hasOwnExport {
		candidates = slices.DeleteFunc(candidates, func(item FileInfo) bool {
			weight := strings.TrimSuffix(item.Name, ".index.json")
			return componentWeightName(weight, transformersWeights) || componentWeightName(weight, diffusersWeights)
		})
	}
	return checkpointIndexes(dir, candidates), false
}

func checkComponentWeights(ctx context.Context, files FileView, dir string, contract componentContract, entry *Entry, result *RuleResult) error {
	items, err := files.ReadDir(ctx, dir)
	if err != nil {
		return componentReadError(dir, err, entry, result)
	}
	// A declared component needs content, even when its layout is unknown.
	// Stateless modules have already returned in validateComponent.
	if !slices.ContainsFunc(items, func(f FileInfo) bool { return f.IsDir || f.Size > 0 }) {
		entry.Incomplete = true
		entry.Missing = append(entry.Missing, dir)
		return nil
	}
	indexes, standard := componentIndexes(dir, items, contract.weightNames)
	if len(indexes) == 0 && !contract.requireWeights {
		return nil
	}
	var weights Entry
	var issues []Issue
	if len(indexes) > 0 {
		weights.Files, err = indexedCheckpointFiles(ctx, files, dir, indexes)
		if err == nil {
			issues, err = checkRequired(ctx, &weights, files)
		}
		if contract.requireWeights && !standard {
			// A variant can satisfy registration without proving the
			// standard layout required for deletion.
			result.Issues = append(result.Issues, Issue{Path: dir, Code: CheckUnverifiedComponent, Detail: "non-standard component weight index"})
		}
	} else {
		weights, issues, err = looseComponentCheckpoint(ctx, dir, files, contract.weightNames, items)
		if err == nil && len(weights.Files) == 0 {
			contractMissing(entry, path.Join(dir, "model weights"))
		}
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			dir = pe.Path
		}
		return componentReadError(dir, err, entry, result)
	}
	mergeComponentWeights(entry, result, weights, issues)
	return nil
}

func mergeComponentWeights(entry *Entry, result *RuleResult, weights Entry, issues []Issue) {
	entry.Files = append(entry.Files, weights.Files...)
	entry.Incomplete = entry.Incomplete || weights.Incomplete
	entry.Missing = append(entry.Missing, weights.Missing...)
	result.Issues = append(result.Issues, issues...)
}

func validateComponentFileSets(ctx context.Context, files FileView, dir string, sets [][]string, entry *Entry, result *RuleResult) error {
	var alternatives []string
	for _, set := range sets {
		var missing []string
		for _, name := range set {
			name = path.Join(dir, name)
			info, err := files.Stat(ctx, name)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return componentReadError(name, err, entry, result)
			}
			if err != nil || info.IsDir || info.Size == 0 {
				missing = append(missing, name)
			}
		}
		if len(missing) == 0 {
			return nil
		}
		alternatives = append(alternatives, strings.Join(missing, " + "))
	}
	contractMissing(entry, strings.Join(alternatives, " or "))
	return nil
}

// contractMissing records a file that only the component contract requires.
// What the model's own files name (a component directory, an index's shards)
// is recorded as plain Missing.
func contractMissing(entry *Entry, name string) {
	entry.Missing = append(entry.Missing, name)
	entry.ContractMissing = append(entry.ContractMissing, name)
}

func componentReadError(name string, err error, entry *Entry, result *RuleResult) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	entry.Incomplete = true
	if errors.Is(err, fs.ErrNotExist) {
		entry.Missing = append(entry.Missing, name)
	} else {
		result.Issues = append(result.Issues, issue(name, "metadata_unreadable", err))
	}
	return nil
}
