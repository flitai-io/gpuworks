package computecontainer

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The tags name the versions the images are built with, and a web port is the
// one the image listens on.
func TestOfficialImagesAreTheOnesTheRecipeBuilds(t *testing.T) {
	raw, err := os.ReadFile("../../../build/compute-container-images/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	recipe := string(raw)
	version := func(pattern string) string {
		found := regexp.MustCompile(pattern).FindStringSubmatch(recipe)
		if found == nil {
			t.Fatalf("the Dockerfile has no %s", pattern)
		}
		return strings.Join(found[1:], "")
	}
	built := map[string]string{
		"ssh":     "ssh",
		"desktop": "desktop",
		"code":    "code" + version(`CODE_SERVER_VERSION=([\d.]+)`),
		"torch":   "torch" + version(`/torch-([\d.]+)%2B`) + "-cuda" + version(`/whl/cu(\d\d)\d`) + "." + version(`/whl/cu\d\d(\d)`),
	}
	if len(officialImages) != len(built) {
		t.Errorf("%d images are offered, %d are built", len(officialImages), len(built))
	}
	for _, image := range officialImages {
		repository, tag, _ := strings.Cut(image.Image, ":")
		if repository != officialRepository || !regexp.MustCompile("^"+regexp.QuoteMeta(built[image.ID])+`-r\d+$`).MatchString(tag) {
			t.Errorf("%s is offered as %s, built as %s", image.ID, image.Image, built[image.ID])
		}
		exposed := ""
		for _, name := range []string{"base", image.ID} { // a stage's own port comes on top of the base's
			stage := recipe[strings.Index(recipe, " AS "+name+"\n"):]
			if next := strings.Index(stage[1:], "\nFROM "); next >= 0 {
				stage = stage[:next]
			}
			if found := regexp.MustCompile(`EXPOSE (\d+)`).FindStringSubmatch(stage); found != nil {
				exposed = found[1]
			}
		}
		if want := map[int]string{0: "22", 6901: "6901", 8080: "8080", 8888: "8888"}[image.WebPort]; exposed != want {
			t.Errorf("%s has its web interface at %d, the image listens on %s", image.ID, image.WebPort, exposed)
		}
		if image.RunProgram != (image.WebPort != 0) || runsByDefault(image.Image) != image.RunProgram {
			t.Errorf("%s runs its program by default: %v, with a web interface at %d", image.ID, image.RunProgram, image.WebPort)
		}
	}
}

func TestEarlierBuildsOfAnOfficialImageRunTheirProgramToo(t *testing.T) {
	for image, want := range map[string]bool{
		officialRepository + ":desktop-r1":               true,
		officialRepository + ":torch2.12.0-cuda12.8-r3":  true,
		officialRepository + ":ssh-r2":                   false,
		"example.com/team/desktop:desktop-r1":            false,
		"example.com/" + officialRepository + ":code-r1": false,
	} {
		if runsByDefault(image) != want {
			t.Errorf("%s runs its program by default: %v", image, !want)
		}
	}
}

// Every offered image can be pulled from the other registries under its tag;
// nothing else is taken for one of them.
func TestAnOfficialImageHasItsCopies(t *testing.T) {
	for _, image := range officialImages {
		_, tag, _ := strings.Cut(image.Image, ":")
		if got := copiesOf(image.Image); !slices.Equal(got, []string{"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-compute-container:" + tag, "quay.io/gpuworks/gpuworks-compute-container:" + tag}) {
			t.Errorf("%s has the copies %v", image.Image, got)
		}
	}
	for _, other := range []string{"ubuntu:24.04", "gpuworks/gpuworks-compute-container-x:1", "example.com/" + officialRepository + ":ssh-r1"} {
		if got := copiesOf(other); got != nil {
			t.Errorf("%s has the copies %v", other, got)
		}
	}
}
