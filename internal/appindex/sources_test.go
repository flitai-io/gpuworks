package appindex

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// finetuneCompose is an app of two images, as the fine-tuning app is, whose
// image_sources list the copies of both.
const finetuneCompose = `name: finetune
x-gpuworks:
  schema: 2
  version: "0.3.3"
  title: {en: Fine-tuning, zh: 模型微调}
  description: {en: Fine-tune models, zh: 微调模型}
  image_sources:
    - swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3
    - quay.io/gpuworks/app-finetune:0.3.3
    - swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3
    - quay.io/gpuworks/app-finetune-trainer:0.3.3
services:
  web:
    image: gpuworks/app-finetune:0.3.3
    x-gpuworks:
      web: {health_path: /healthz}
  train:
    image: gpuworks/app-finetune-trainer:0.3.3
    profiles: [job]
    x-gpuworks:
      job:
        title: {en: Train, zh: 训练}
`

// Each image of the index carries the sources that name it, not every
// source of the file; an index that lists every source for every image (as
// one built before the sources were split per image) does not match the
// file.
func TestEachImageCarriesItsOwnSources(t *testing.T) {
	src := t.TempDir()
	appDir(t, src, "finetune", finetuneCompose, nil)
	files, x, err := Build(src, BuildOptions{Known: known, Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	want := []Image{
		{Ref: "gpuworks/app-finetune:0.3.3", Sources: []string{
			"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3", "quay.io/gpuworks/app-finetune:0.3.3"}},
		{Ref: "gpuworks/app-finetune-trainer:0.3.3", Sources: []string{
			"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3", "quay.io/gpuworks/app-finetune-trainer:0.3.3"}},
	}
	got := x.Apps[0].Versions[0].Images
	if len(got) != len(want) {
		t.Fatalf("images %+v", got)
	}
	for i := range want {
		if got[i].Ref != want[i].Ref || !slices.Equal(got[i].Sources, want[i].Sources) {
			t.Fatalf("image %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if _, err := ParseFiles(files, known); err != nil {
		t.Fatalf("the built index does not verify: %v", err)
	}

	spec, problems := appspec.Lint([]byte(finetuneCompose), known)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	every := x.Apps[0].Versions[0]
	every.Images = slices.Clone(every.Images)
	for i := range every.Images {
		every.Images[i].Sources = slices.Clone(spec.ImageSources)
	}
	if err := Matches("finetune", every, spec); codeOf(t, err) != CodeComposeMismatch {
		t.Fatalf("every source for every image: %v", err)
	}
}

// A file whose source is in a service image's repository with another tag
// is not built into an index.
func TestBuildRefusesASourceOfAnotherTag(t *testing.T) {
	src := t.TempDir()
	appDir(t, src, "finetune", strings.Replace(finetuneCompose, "    - quay.io/gpuworks/app-finetune-trainer:0.3.3\n",
		"    - quay.io/gpuworks/app-finetune-trainer:0.3.2\n", 1), nil)
	_, _, err := Build(src, BuildOptions{Known: known, Now: fixed})
	var ie *Error
	if codeOf(t, err) != CodeComposeInvalid || !errors.As(err, &ie) || ie.Params["first"] != appspec.CodeImageSourceMismatch {
		t.Fatalf("a source of the trainer's 0.3.2: %v", err)
	}
}
