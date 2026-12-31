package modelscan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// InspectDir states what dir holds: the metadata rules' report, every
// finding, the directory's size and the huggingface revision its files share. root, when not empty, is the storage mount dir lies under; metadata
// of dir's ancestors within it is part of the report.
//
// It judges nothing. An error means dir could not be inspected at all
// (absent, not a directory, unreadable, outside root), never that it is not a
// model: what the server may register is decided from the findings.
func InspectDir(ctx context.Context, root, dir string) (modelmetadata.DirInspection, error) {
	// Stat first, so an absent directory is reported as fs.ErrNotExist.
	info, err := os.Stat(dir)
	if err != nil {
		return modelmetadata.DirInspection{}, err
	}
	if !info.IsDir() {
		return modelmetadata.DirInspection{}, fmt.Errorf("path is not a directory: %s", dir)
	}
	var report modelmetadata.Report
	if root != "" {
		report, err = ParseMetadataWithin(ctx, root, dir)
	} else {
		report, err = ParseMetadata(ctx, dir)
	}
	if err != nil {
		return modelmetadata.DirInspection{}, err
	}
	var sizes map[string]int64
	if len(report.Entries) == 1 && len(report.Entries[0].RankSubfolders) > 0 {
		sizes = make(map[string]int64)
		for _, name := range report.Entries[0].RankSubfolders {
			sizes[name] = 0
		}
	}
	contents, err := readModelDir(dir, sizes)
	if err != nil {
		return modelmetadata.DirInspection{}, err
	}
	hf, mixed := inspectHuggingFaceCommit(dir)
	out := modelmetadata.DirInspection{Path: dir, Report: report, Revision: hf}
	switch {
	case contents.unfinished != "":
		out.Findings = append(out.Findings, modelmetadata.Finding{Check: modelmetadata.CheckUnfinishedDownload, Path: contents.unfinished})
	case contents.payload == 0:
		out.Findings = append(out.Findings, modelmetadata.Finding{Check: modelmetadata.CheckEmptyModelDir})
	default:
		out.SizeBytes = contents.total
		if len(sizes) > 0 {
			if mixed {
				out.RankFinding = &modelmetadata.Finding{Check: modelmetadata.CheckRankRevisionConflict}
			} else {
				out.RankDirectories, out.RankRevision, out.RankFinding = rankDirectories(dir, report.Entries[0].RankSubfolders, sizes, hf)
			}
		}
	}
	out.Findings = append(out.Findings, report.Findings()...)
	// Only findings need an upgrade hint. Keep the existing wire format
	// for inspections without findings.
	out.ChecksComponentDeclarations = len(out.Findings) != 0
	return out, ctx.Err()
}

// rankDirectories reports the group as a whole or not at all. The same
// directory can still be registered as one model when a rank isn't portable.
func rankDirectories(dir string, names []string, sizes map[string]int64, hf string) ([]modelmetadata.RankDirectory, string, *modelmetadata.Finding) {
	if len(names) != len(sizes) {
		return nil, "", nil
	}
	revision, ok := rankCommit(dir, "", hf)
	if !ok {
		return nil, "", &modelmetadata.Finding{Check: modelmetadata.CheckRankRevisionConflict}
	}
	ranks := make([]modelmetadata.RankDirectory, len(names))
	for index, name := range names {
		if sizes[name] <= 0 || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, `/\`) {
			return nil, "", nil
		}
		child := filepath.Join(dir, name)
		if info, err := os.Lstat(child); err != nil || !info.IsDir() {
			return nil, "", nil
		}
		childHF, mixed := inspectHuggingFaceCommit(child)
		revision, ok = rankCommit(child, revision, childHF)
		if mixed || !ok {
			return nil, "", &modelmetadata.Finding{Check: modelmetadata.CheckRankRevisionConflict, Path: name}
		}
		ranks[index] = modelmetadata.RankDirectory{Rank: index, Subfolder: name, SizeBytes: sizes[name]}
	}
	return ranks, revision, nil
}

// Only concrete commits corroborate a group. Neither directory names nor the
// producer's source path in a DSW header identify a revision.
func rankCommit(dir, known, hf string) (string, bool) {
	var markerCommit, ms string
	if info, err := os.Lstat(filepath.Join(dir, CompletionMarker)); err == nil && info.Mode().IsRegular() {
		marker, _ := readMarker(dir)
		markerCommit = marker.Revision
	}
	mv := filepath.Join(dir, modelmetadata.ModelScopeVersionMarker)
	if info, err := os.Lstat(mv); err == nil && info.Mode().IsRegular() {
		ms = modelScopeRevision(mv)
	}
	for _, rev := range []string{markerCommit, ms, hf} {
		if !isHex40(rev) {
			continue
		}
		if known != "" && !strings.EqualFold(known, rev) {
			return "", false
		}
		known = strings.ToLower(rev)
	}
	return known, true
}
