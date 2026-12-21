package inferencecatalog

import (
	"errors"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Only bundles with a pinned manifest in the APK can become local files.
// Sizes sum the 43 SHA-256 checked files, excluding repository metadata.
type androidArtifact struct {
	directory, quant string
	bytes            int64
}

var androidArtifacts = map[string]androidArtifact{
	proto.AndroidQ2K: {"qwen4-q2k", "Q2_K", 24115828898},
	proto.AndroidQ40: {"qwen4-q40", "Q4_0", 31856244122},
}

// AndroidProfile maps the exact repository identity, never a display name,
// arbitrary revision or GGUF subfolder, to a native launch.
func AndroidProfile(m *store.Model) string {
	if m == nil || m.Source != "modelscope" || m.Revision != "" || m.ArtifactSubfolder != "" {
		return ""
	}
	for _, p := range hexagonTemplates {
		if p.Start != "" && strings.EqualFold(p.Repo, m.SourceID) {
			return p.ID
		}
	}
	return ""
}

// SyncAndroidInventory runs once per registration, including for a cordoned
// node. A changed bundle set triggers a new registration. Ignore unknown caps.
func SyncAndroidInventory(st *store.Store, nodeID uint, caps []string) error {
	n, err := st.NodeByID(nodeID)
	if err != nil {
		return err
	}
	if n.OS != "android" || n.Arch != "arm64" || len(n.GPUs) != 1 {
		return nil
	}
	for _, p := range AndroidTemplates(n.GPUVendor, n.GPUs[0].ArchID) {
		a, ok := androidArtifacts[p.ID]
		if !ok {
			continue
		}
		present := slices.Contains(caps, proto.AndroidBundleCap+p.ID)
		if err := syncAndroidFile(st, n, p, a, present); err != nil {
			return err
		}
	}
	return nil
}

func syncAndroidFile(st *store.Store, n *store.Node, p AndroidTemplate, a androidArtifact, present bool) error {
	path := "/data/user/0/ai.gpuworks.qcom/files/" + a.directory
	m, err := st.FindModelArtifact(p.Repo, "modelscope", "", "")
	if errors.Is(err, store.ErrNotFound) {
		if !present {
			return nil
		}
		m, err = st.FindOrCreateModel(&store.Model{Source: "modelscope", SourceID: p.Repo, Name: p.Name,
			QuantLabel: a.quant, WeightBytes: a.bytes, ContextLength: 4096, Operations: `[{"type":"openai.chat"}]`, InputModalities: `["text"]`})
	}
	if err != nil {
		return err
	}
	ref := store.FileRef{ModelID: m.ID, NodeID: n.ID, StorageID: st.DefaultLocalStorageID()}
	f, err := st.ModelFileAt(ref)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if !present {
		if f != nil && f.State == proto.MFRegistered && f.Path == path {
			return st.DeleteModelFileRow(f.ID)
		}
		return nil
	}
	if f == nil {
		if _, err = st.RegisterModelFile(ref, path, a.bytes); err != nil {
			return err
		}
	}
	return st.BindAndroidModel(n.ID, n.UUID, p.ID, m.ID)
}
