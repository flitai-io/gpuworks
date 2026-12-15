package planning

import (
	"errors"

	"gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func resolveL2Sleep(dep *store.Deployment, named []store.Instance) (int, *SleepRefusal) {
	for i := range named {
		in := &named[i]
		if !store.HoldsSleepIntent(in) {
			continue
		}
		image := in.SleepImage()
		if image == "" {
			image = dep.Image
		}
		if engines.L2ReloadKnownBroken(image, in.ImageDigestID) {
			return 0, unsupportedL2Image(image)
		}
	}
	return proto.SleepLevelL2, nil
}

func sleepImageRefusal(err error) *SleepRefusal {
	var product *messages.ProductError
	if errors.As(err, &product) && product.Code() == messages.ErrorSleepL2ImageUnsupported {
		return &SleepRefusal{Code: product.Code(), Params: product.Params()}
	}
	return nil
}

func unsupportedL2Image(image string) *SleepRefusal {
	return &SleepRefusal{Code: messages.ErrorSleepL2ImageUnsupported, Params: map[string]any{"image": image}}
}
