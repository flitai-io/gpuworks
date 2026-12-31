package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestResolveImageMetadata(t *testing.T) {
	st, err := Open(memdb.DSN(t, "resolve_image_metadata"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const (
		officialRef = "gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.34.0-r1"
		mirrorRef   = "quay.io/gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.34.0-r1"
		archiveRef  = "https://mirror.example/runner.tar.gz"
		digest      = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		customRef   = "private.example/custom-runner:v1"
		customDig   = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	if _, err := st.UpsertImage(&Image{
		ImageRef:         officialRef,
		Engine:           "vllm",
		EngineVersion:    "0.34.0",
		Framework:        "cuda",
		FrameworkVersion: "13.0",
		Arch:             "amd64",
		Source:           "official",
		Enabled:          true,
		RegistryDigest:   digest,
		RegistrySources:  `["` + archiveRef + `","` + mirrorRef + `"]`,
		VLLMOmni:         new(true),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertImage(&Image{
		ImageRef:         customRef,
		Engine:           "vllm",
		EngineVersion:    "0.34.0",
		Framework:        "cuda",
		FrameworkVersion: "13.0",
		Arch:             "amd64",
		Source:           "custom",
		Enabled:          true,
		RegistryDigest:   customDig,
		VLLMOmni:         new(true),
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		ref       string
		wantRef   string
		wantFound bool
	}{
		{name: "exact official ref", ref: officialRef, wantRef: officialRef, wantFound: true},
		{name: "exact custom ref", ref: customRef, wantRef: customRef, wantFound: true},
		{name: "official primary repository by digest", ref: "gpuworks/gpuworks-runner@" + digest, wantRef: officialRef, wantFound: true},
		{name: "official primary repository with custom tag and digest", ref: "docker.io/gpuworks/gpuworks-runner:custom@" + digest, wantRef: officialRef, wantFound: true},
		{name: "official mirror repository by digest", ref: "quay.io/gpuworks/gpuworks-runner@" + digest, wantRef: officialRef, wantFound: true},
		{name: "archive URL is not treated as a registry mirror", ref: "mirror.example/runner.tar.gz@" + digest, wantFound: false},
		{name: "different repository with official digest is ignored", ref: "other.example/gpuworks-runner@" + digest, wantFound: false},
		{name: "custom image is not matched by digest fallback", ref: "private.example/custom-runner@" + customDig, wantFound: false},
		{name: "unknown unpinned ref", ref: "gpuworks/gpuworks-runner:does-not-exist", wantFound: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, err := st.ResolveImageMetadata(tc.ref)
			if !tc.wantFound {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("ResolveImageMetadata(%q) = (%+v, %v), want ErrNotFound", tc.ref, row, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveImageMetadata(%q) failed: %v", tc.ref, err)
			}
			if row.ImageRef != tc.wantRef || row.EngineVersion != "0.34.0" {
				t.Fatalf("ResolveImageMetadata(%q) = {ImageRef:%q EngineVersion:%q}, want %q / 0.34.0", tc.ref, row.ImageRef, row.EngineVersion, tc.wantRef)
			}
		})
	}

	if got := st.ImageOmniSupport("quay.io/gpuworks/gpuworks-runner@" + digest); got == nil || !*got {
		t.Fatalf("ImageOmniSupport(official mirror digest) = %v, want *true", got)
	}
	if got := st.ImageOmniSupport(customRef); got != nil {
		t.Fatalf("ImageOmniSupport(custom) = %v, want nil", *got)
	}
	if got := st.ImageOmniSupport("gpuworks/gpuworks-runner:missing"); got != nil {
		t.Fatalf("ImageOmniSupport(missing) = %v, want nil", *got)
	}
}
