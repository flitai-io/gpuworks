package modelmetadata

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
)

// Only these HGN v2 trunks are used by the gfx1151 profiles. Draft, vision,
// n-gram and alternative quantization files can coexist in the same repository.
// Halogen reads its model ID from the 64-byte field at offset 40 of an HGN1 header.
func parseHalogen(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	items, err := files.ReadDir(ctx, in.Path)
	if err != nil {
		return RuleResult{}, err
	}
	var r RuleResult
	for _, item := range items {
		var modelID string
		switch item.Name {
		case "qwen38-27b-ht4.hgn":
			modelID = "qwen3.8-27b-ht4"
		case "qwen38-flash-next-v2.hgn":
			modelID = "qwen3.8-flash-next-v2"
		case "inkling2-mini.hgn":
			modelID = "inkling2-mini"
		default:
			continue
		}
		name := path.Join(in.Path, item.Name)
		valid, err := validHGN(ctx, files, name, modelID)
		if err != nil {
			return r, err
		}
		if !valid {
			r.Issues = append(r.Issues, unrecognized(name, "Halogen checkpoint header, identity or file size does not match").Issues...)
			continue
		}
		// The validated trunk identifies a standalone model even when
		// a surrounding repository also lists the directory as a component.
		tokenizer := path.Join(in.Path, "tokenizer/tokenizer.json")
		entry := Entry{
			Path: in.Path, Format: "halogen", Independent: true,
			Files: []string{name, tokenizer},
		}
		issues, err := checkRequired(ctx, &entry, files)
		if err != nil {
			return r, err
		}
		if !entry.Incomplete {
			// A Git checkout may contain the small LFS pointer instead of tokenizer JSON.
			const pointer = "version https://git-lfs.github.com/spec/v1"
			prefix, err := files.ReadRange(ctx, tokenizer, 0, int64(len(pointer)))
			if err != nil && !errors.Is(err, io.EOF) {
				return r, metadataError(tokenizer, err)
			}
			if string(prefix) == pointer {
				entry.Incomplete = true
				issues = append(issues, Issue{Path: tokenizer, Code: "invalid_metadata", Detail: "Git LFS pointer: download the tokenizer contents"})
			}
		}
		if modelID == "qwen3.8-flash-next-v2" {
			table := path.Join(in.Path, "qwen38-flash-next-ngram.hgn")
			entry.Files = append(entry.Files, table)
			ok, err := validHGN(ctx, files, table, "qwen3.8-flash-next-ngram")
			switch {
			case errors.Is(err, fs.ErrNotExist):
				entry.Missing = append(entry.Missing, table)
			case err != nil:
				return r, err
			case !ok:
				issues = append(issues, Issue{Path: table, Code: "invalid_metadata", Detail: "expected a complete Halogen n-gram checkpoint"})
			}
			entry.Incomplete = entry.Incomplete || !ok
		}
		r.Entries = append(r.Entries, entry)
		r.Issues = append(r.Issues, issues...)
	}
	return r, nil
}

// Validate just the fixed HGN1 v2 header; the mmap table can exceed 50 GB.
func validHGN(ctx context.Context, files FileView, name, modelID string) (bool, error) {
	const headerSize = 104
	info, err := files.Stat(ctx, name)
	if err != nil {
		return false, metadataError(name, err)
	}
	if info.IsDir || info.Size <= headerSize {
		return false, nil
	}
	h, err := files.ReadRange(ctx, name, 0, headerSize)
	if err != nil {
		return false, metadataError(name, err)
	}
	return len(h) == headerSize && string(h[:4]) == "HGN1" &&
		binary.LittleEndian.Uint32(h[4:8]) == 2 &&
		binary.LittleEndian.Uint64(h[32:40]) == uint64(info.Size) &&
		strings.TrimRight(string(h[40:]), "\x00") == modelID, nil
}
