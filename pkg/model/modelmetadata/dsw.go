package modelmetadata

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// DSW v1 and v2 share a 4096-byte header. Only read through the model
// and source fields. See engine/weights/dsw.h at MiaAI-Lab/DeepSeek-V4.1-Flash-1214-4x-DGX-Sparks@2f87081.
const (
	dswMagic      = "DSGB10W1"
	dswHeaderSize = 4096
	dswPrefixSize = 392
)

type dswShard struct {
	name, model, source string
	rank, world         uint32
	valid               bool
}

func dswShards(ctx context.Context, files FileView, dir string, entries []FileInfo) ([]dswShard, error) {
	var shards []dswShard
	for _, f := range entries {
		if f.IsDir || !strings.EqualFold(path.Ext(f.Name), ".dsw") {
			continue
		}
		name := path.Join(dir, f.Name)
		info, err := files.Stat(ctx, name)
		if err != nil {
			return nil, metadataError(name, err)
		}
		if info.IsDir || info.Size < int64(len(dswMagic)) {
			continue
		}
		h, err := files.ReadRange(ctx, name, 0, min(info.Size, dswPrefixSize))
		if err != nil {
			return nil, metadataError(name, err)
		}
		if len(h) < len(dswMagic) || string(h[:len(dswMagic)]) != dswMagic {
			continue
		}
		if len(h) < dswPrefixSize {
			shards = append(shards, dswShard{name: name})
			continue
		}
		le := binary.LittleEndian
		version := le.Uint32(h[8:])
		rank, world := le.Uint32(h[16:]), le.Uint32(h[20:])
		// The producer's source path is only a grouping key. Never open it.
		model, _, _ := strings.Cut(string(h[72:136]), "\x00")
		source, _, _ := strings.Cut(string(h[136:]), "\x00")
		shards = append(shards, dswShard{
			name: name, model: model, source: source, rank: rank, world: world,
			valid: (version == 1 || version == 2) && le.Uint32(h[12:]) == dswHeaderSize &&
				info.Size >= dswHeaderSize && rank < world && le.Uint64(h[56:]) == uint64(info.Size),
		})
	}
	return shards, nil
}

func discoverDSW(ctx context.Context, dir string, files FileView) ([]dswShard, error) {
	items, err := files.ReadDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	shards, err := dswShards(ctx, files, dir, items)
	if err != nil || len(shards) > 0 {
		return shards, err
	}
	// A complete child is a separate model. Only assemble split files from
	// peers one level down, with one shard per directory.
	for _, item := range items {
		if !item.IsDir || strings.HasPrefix(item.Name, ".") {
			continue
		}
		child := path.Join(dir, item.Name)
		sub, err := files.ReadDir(ctx, child)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		group, err := dswShards(ctx, files, child, sub)
		if err != nil {
			return nil, err
		}
		if len(group) == 1 && (group[0].world > 1 || !group[0].valid) {
			shards = append(shards, group[0])
		}
	}
	return shards, nil
}

func parseDSW(ctx context.Context, in Input, files FileView) (RuleResult, error) {
	shards, err := discoverDSW(ctx, in.Path, files)
	if err != nil || len(shards) == 0 {
		return RuleResult{}, err
	}
	var first dswShard
	var r RuleResult
	e := Entry{Path: in.Path, Format: "dsw", Incomplete: true}
	found := make(map[uint32]bool, len(shards))
	var peers []dswShard
	var configs []string
	for _, s := range shards {
		if !s.valid || first.valid && s.world != first.world {
			r.Issues = append(r.Issues, Issue{Path: s.name, Code: "invalid_metadata", Detail: "invalid or conflicting DSW headers"})
			continue
		}
		if !first.valid {
			first = s
		}
		if s.model != first.model || s.source != first.source {
			return unrecognized(in.Path, "DSW files name different models or sources"), nil
		}
		if found[s.rank] {
			r.Issues = append(r.Issues, Issue{Path: s.name, Code: "invalid_metadata", Detail: "duplicate DSW rank"})
		} else {
			found[s.rank] = true
			peers = append(peers, s)
			e.Files = append(e.Files, s.name)
		}
		dir := path.Dir(s.name)
		if dir != in.Path {
			r.Components = append(r.Components, Reference{Path: dir, Role: "component", Source: s.name})
			rel := strings.TrimPrefix(dir, in.Path+"/")
			if exists(ctx, files, path.Join(dir, "config.json")) {
				configs = append(configs, path.Join(rel, "config.json"))
			}
		}
	}
	// A lone partial download (or copies of one rank) cannot establish that
	// its parent owns the group. Leave the child available for registration.
	split := path.Dir(shards[0].name) != in.Path
	if split && len(peers) < 2 {
		return RuleResult{}, nil
	}
	if !first.valid {
		return r, nil
	}
	r.Repository = true
	if !split && len(peers) == 1 && first.world > 1 {
		r.Components = dswRankComponents(ctx, files, in.Path)
	}
	if len(configs) == 1 {
		e.FallbackConfig = configs[0]
	}
	if uint32(len(found)) < first.world {
		// Report the first absent rank without allocating or iterating to an untrusted count.
		var missing uint32
		for found[missing] {
			missing++
		}
		if hint := dswNameHint(in.Path, peers, missing); hint != "" {
			e.Missing = []string{hint}
			if path.Dir(hint) != in.Path {
				r.Components = append(r.Components, dswCompanions(ctx, files, in.Path, peers, found)...)
			}
		} else {
			r.Issues = append(r.Issues, Issue{Path: in.Path, Code: CheckDeclaredFileMissing, Detail: fmt.Sprintf("missing DSW rank %d of %d", missing, first.world)})
		}
	}
	// The header can establish the DSW group, but cannot authorize removal
	// of unrelated files in the tree.
	e.DeclaredFilesPresent = uint32(len(found)) == first.world && len(r.Issues) == 0
	if split && e.DeclaredFilesPresent {
		// discoverDSW found one shard per immediate child. Only once all
		// ranks are accounted for is it safe to index by the header's rank.
		e.RankSubfolders = make([]string, len(peers))
		for _, peer := range peers {
			e.RankSubfolders[peer.rank] = path.Base(path.Dir(peer.name))
		}
	}
	r.Entries = []Entry{e}
	return r, nil
}

// A standalone rank may carry a tower whose directory repeats the rank's
// configuration. Require both the named sub-config and an identical copy.
func dswRankComponents(ctx context.Context, files FileView, dir string) []Reference {
	source := path.Join(dir, "config.json")
	raw, err := readDocument(ctx, files, source)
	var config map[string]json.RawMessage
	if err != nil || len(raw) == 0 || json.Unmarshal(raw, &config) != nil {
		return nil
	}
	items, _ := files.ReadDir(ctx, dir)
	var refs []Reference
	for _, item := range items {
		sub := config[item.Name+"_config"]
		if !item.IsDir || len(sub) == 0 || sub[0] != '{' {
			continue
		}
		child := path.Join(dir, item.Name)
		if other, err := readDocument(ctx, files, path.Join(child, "config.json")); err == nil && bytes.Equal(raw, other) {
			refs = append(refs, Reference{Path: child, Role: "component", Source: source})
		}
	}
	return refs
}

// Check every surviving companion directory, even when several ranks are
// missing. Bound the work by the directory listing, never the header's world.
func dswCompanions(ctx context.Context, files FileView, base string, peers []dswShard, found map[uint32]bool) []Reference {
	first := peers[0]
	prefix, suffix, ok := strings.Cut(path.Base(path.Dir(first.name)), strconv.FormatUint(uint64(first.rank), 10))
	if !ok {
		return nil
	}
	items, _ := files.ReadDir(ctx, base)
	var refs []Reference
	for _, item := range items {
		if !item.IsDir || strings.HasPrefix(item.Name, ".") {
			continue
		}
		number, ok := strings.CutPrefix(item.Name, prefix)
		if !ok || !strings.HasSuffix(number, suffix) {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(number, suffix), 10, 32)
		rank := uint32(n)
		if err != nil || rank >= first.world || found[rank] {
			continue
		}
		dir := path.Join(base, item.Name)
		if path.Dir(dswNameHint(base, peers, rank)) == dir && dswHasCompanion(ctx, files, dir, rank, peers) {
			refs = append(refs, Reference{Path: dir, Role: "component", Source: first.name})
		}
	}
	return refs
}

// Only suggest a missing name if the observed paths agree on a convention.
// The rank count and membership come from the headers, never this hint.
func dswNameHint(base string, shards []dswShard, rank uint32) string {
	if len(shards) < 2 {
		return ""
	}
	var hint string
	for _, p := range shards {
		rel := strings.TrimPrefix(p.name, base+"/")
		next := strings.ReplaceAll(rel, strconv.FormatUint(uint64(p.rank), 10), strconv.FormatUint(uint64(rank), 10))
		if rel == next || hint != "" && hint != next {
			return ""
		}
		hint = next
	}
	return path.Join(base, hint)
}

// A predicted name cannot establish ownership. For an absent shard require a
// separate rank-specific companion layout shared with every observed peer.
// Never hide an independent checkpoint based on directory resemblance.
func dswHasCompanion(ctx context.Context, files FileView, dir string, rank uint32, peers []dswShard) bool {
	items, err := files.ReadDir(ctx, dir)
	if err != nil || len(checkpointWeights(dir, items)) != 0 || len(checkpointIndexes(dir, items)) != 0 {
		return false
	}
	id := strconv.FormatUint(uint64(rank), 10)
	for _, item := range items {
		if !item.IsDir {
			continue
		}
		parts, err := files.ReadDir(ctx, path.Join(dir, item.Name))
		if err != nil {
			continue
		}
		for _, part := range parts {
			k := strings.LastIndex(part.Name, id)
			if part.IsDir || k < 0 || part.Size <= 0 {
				continue
			}
			matched := true
			for _, peer := range peers {
				sibling := part.Name[:k] + strconv.FormatUint(uint64(peer.rank), 10) + part.Name[k+len(id):]
				if !exists(ctx, files, path.Join(path.Dir(peer.name), item.Name, sibling)) {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}
	return false
}
