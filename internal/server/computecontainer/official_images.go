package computecontainer

import (
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// officialRepository holds the images of build/compute-container-images. A
// published tag never changes; a new build gets the next -rN.
const officialRepository = "gpuworks/gpuworks-compute-container"

// officialCopies are the other repositories the same tags are published to,
// for nodes that reach Docker Hub slowly or not at all.
var officialCopies = []string{"swr.cn-southwest-2.myhuaweicloud.com/" + officialRepository, "quay.io/" + officialRepository}

// copiesOf are the other references of image when it is an official one.
func copiesOf(image string) []string {
	tag, official := strings.CutPrefix(image, officialRepository+":")
	if !official {
		return nil
	}
	out := make([]string, len(officialCopies))
	for i, repository := range officialCopies {
		out[i] = repository + ":" + tag
	}
	return out
}

// officialImages are what the create form suggests first. Besides that only
// what runs in a container of one by default differs (runsByDefault).
var officialImages = []dto.ComputeContainerOfferImage{
	{ID: "torch", Image: officialRepository + ":torch2.13.0-cuda12.9-r1", WebPort: 8888, RunProgram: true, Vendor: accelerator.VendorNVIDIA},
	{ID: "code", Image: officialRepository + ":code4.146.0-r1", WebPort: 8080, RunProgram: true},
	{ID: "desktop", Image: officialRepository + ":desktop-r2", WebPort: 6901, RunProgram: true},
	{ID: "ssh", Image: officialRepository + ":ssh-r1"},
}

// runsByDefault reports whether a container of image runs the image's program
// when the request does not say: the web interface of an official image is what
// it was chosen for, while the program of any other image may fill the cards.
// Every build of an official image counts, not only the one offered now: a
// template or a script goes on naming the build it was written with.
func runsByDefault(image string) bool {
	tag, official := strings.CutPrefix(image, officialRepository+":")
	return official && slices.ContainsFunc(officialImages, func(offered dto.ComputeContainerOfferImage) bool {
		return offered.RunProgram && strings.HasPrefix(tag, offered.ID)
	})
}
