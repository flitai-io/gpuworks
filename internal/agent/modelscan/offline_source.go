package modelscan

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"

	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

var offlineRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
var offlineCommit = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// The transfer receipt declares provenance. Its checked_files count is not a
// digest and never changes directory admission or proves content integrity.
func offlineSource(ctx context.Context, dir string) *modelmetadata.OfflineSource {
	v, err := OpenView(dir)
	if err != nil {
		return nil
	}
	defer v.Close()
	const limit = 16384
	raw, err := v.ReadRange(ctx, ".gpuworks-offline-source.json", 0, limit+1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(raw) > limit {
		return nil
	}
	var receipt struct {
		Repo     string
		Revision string
		Checked  int `json:"checked_files"`
	}
	if json.Unmarshal(raw, &receipt) != nil || receipt.Checked <= 0 || !offlineCommit.MatchString(receipt.Revision) {
		return nil
	}
	fields := strings.Fields(receipt.Repo)
	if len(fields) == 2 && (strings.EqualFold(fields[0], "ModelScope") || strings.EqualFold(fields[0], "HuggingFace")) {
		fields = fields[1:]
	}
	if len(fields) != 1 || !offlineRepo.MatchString(fields[0]) {
		return nil
	}
	return &modelmetadata.OfflineSource{Repo: fields[0], Revision: strings.ToLower(receipt.Revision)}
}
