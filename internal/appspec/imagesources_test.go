package appspec

import (
	"slices"
	"testing"
)

// A source is a copy of the image whose repository path below the registry
// host and tag (or digest) it shares.
func TestImageSourceNames(t *testing.T) {
	for _, c := range []struct {
		source, image string
		want          bool
	}{
		{"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3", "gpuworks/app-finetune-trainer:0.3.3", true},
		{"quay.io/gpuworks/app-finetune-trainer:0.3.3", "gpuworks/app-finetune-trainer:0.3.3", true},
		{"quay.io/gpuworks/app-finetune-trainer:0.3.3", "docker.io/gpuworks/app-finetune-trainer:0.3.3", true},
		{"quay.io/gpuworks/app-finetune-trainer:0.3.3", "gpuworks/app-finetune:0.3.3", false},
		{"quay.io/gpuworks/app-finetune:0.3.3", "gpuworks/app-finetune-trainer:0.3.3", false},
		{"quay.io/gpuworks/app-finetune-trainer:0.3.2", "gpuworks/app-finetune-trainer:0.3.3", false},
		// The path is the whole path below the host: a mirror that adds a
		// project in front names another repository.
		{"registry.example.com/mirror/gpuworks/app-acceptance:0.6.3", "gpuworks/app-acceptance:0.6.3", false},
		{"registry.example.com:5000/gpuworks/app-acceptance:0.6.3", "gpuworks/app-acceptance:0.6.3", true},
		{"localhost/gpuworks/app-acceptance:0.6.3", "gpuworks/app-acceptance:0.6.3", true},
		// A Docker Hub image of one segment is library/<name>.
		{"mirror.example/library/nginx:1.27", "nginx:1.27", true},
		{"docker.io/nginx:1.27", "nginx:1.27", true},
		{"mirror.example/nginx:1.27", "nginx:1.27", false},
		// The repository folds case; the tag does not.
		{"quay.io/GPUWorks/app-pipelines:0.2.4", "gpuworks/app-pipelines:0.2.4", true},
		{"quay.io/gpuworks/app-pipelines:V1", "gpuworks/app-pipelines:v1", false},
		// No tag is the tag latest.
		{"quay.io/gpuworks/app-pipelines", "gpuworks/app-pipelines:latest", true},
		{"quay.io/gpuworks/app-pipelines", "gpuworks/app-pipelines", true},
		{"quay.io/gpuworks/app-pipelines", "gpuworks/app-pipelines:0.2.4", false},
		// A digest names the image with that digest, with or without a tag;
		// a tag never names an image given by digest alone.
		{"quay.io/gpuworks/app-x@sha256:" + hex64, "gpuworks/app-x@sha256:" + hex64, true},
		{"quay.io/gpuworks/app-x@sha256:" + hex64, "gpuworks/app-x:1@sha256:" + hex64, true},
		{"quay.io/gpuworks/app-x@sha256:" + hex64, "gpuworks/app-x:1", false},
		{"quay.io/gpuworks/app-x:1", "gpuworks/app-x@sha256:" + hex64, false},
		{"quay.io/gpuworks/app-x:1", "gpuworks/app-x:1@sha256:" + hex64, true},
		{"", "gpuworks/app-x:1", false},
		{"quay.io/gpuworks/app-x:1", "", false},
		{"quay.io/", "gpuworks/app-x:1", false},
	} {
		if got := ImageSourceNames(c.source, c.image); got != c.want {
			t.Errorf("ImageSourceNames(%q, %q) = %v, want %v", c.source, c.image, got, c.want)
		}
	}
}

const hex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// finetuneLike is an app of two images listing the copies of both, and of
// a workspace image of a third repository.
func finetuneLike(extra ...string) string {
	sources := []string{
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3",
		"quay.io/gpuworks/app-finetune:0.3.3",
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3",
		"quay.io/gpuworks/app-finetune-trainer:0.3.3",
		"quay.io/gpuworks/app-workspaces-ssh-base:0.1.3",
	}
	meta := "image_sources:\n"
	for _, s := range append(sources, extra...) {
		meta += "  - " + s + "\n"
	}
	return doc(meta,
		service("web", "image: gpuworks/app-finetune:0.3.3"),
		service("train", "image: gpuworks/app-finetune-trainer:0.3.3", "profiles: [job]",
			"x-gpuworks:\n  job:\n    title: {en: Train, zh: 训练}"))
}

func TestImageSourcesFor(t *testing.T) {
	spec, problems := Lint([]byte(finetuneLike()), []string{"nvidia"})
	if len(problems) > 0 {
		t.Fatalf("problems: %v", problems)
	}
	for image, want := range map[string][]string{
		"gpuworks/app-finetune:0.3.3": {"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3", "quay.io/gpuworks/app-finetune:0.3.3"},
		"gpuworks/app-finetune-trainer:0.3.3": {"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3",
			"quay.io/gpuworks/app-finetune-trainer:0.3.3"},
		"gpuworks/app-workspaces-ssh-base:0.1.3": {"quay.io/gpuworks/app-workspaces-ssh-base:0.1.3"},
		"gpuworks/app-workspaces-ssh-base:0.1.2": {},
	} {
		if got := spec.ImageSourcesFor(image); got == nil || !slices.Equal(got, want) {
			t.Errorf("ImageSourcesFor(%s) = %#v, want %v", image, got, want)
		}
	}
	if got := spec.ServiceImageOf("quay.io/gpuworks/app-finetune-trainer:0.3.3"); got != "gpuworks/app-finetune-trainer:0.3.3" {
		t.Errorf("ServiceImageOf = %q", got)
	}
	if got := spec.ServiceImageOf("quay.io/gpuworks/app-workspaces-ssh-base:0.1.3"); got != "" {
		t.Errorf("a workspace image's source names a service image: %q", got)
	}
}

// Lint refuses a source in a service image's repository with another tag
// (the image moved on, the source did not); Parse, which reads stored
// files, does not. A source of another repository passes: it may name a
// workspace image.
func TestImageSourceOfAServiceRepositoryWithAnotherTag(t *testing.T) {
	text := finetuneLike("quay.io/gpuworks/app-finetune-trainer:0.3.2")
	_, problems := Lint([]byte(text), []string{"nvidia"})
	if len(problems) != 1 || problems[0].Code != CodeImageSourceMismatch || problems[0].Path != "x-gpuworks.image_sources[5]" ||
		problems[0].Params["source"] != "quay.io/gpuworks/app-finetune-trainer:0.3.2" || problems[0].Params["image"] != "gpuworks/app-finetune-trainer:0.3.3" ||
		problems[0].Line == 0 {
		t.Fatalf("problems: %v", problems)
	}
	if _, problems := Parse([]byte(text)); len(problems) != 0 {
		t.Fatalf("Parse: %v", problems)
	}
}
