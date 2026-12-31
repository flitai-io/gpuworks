package imagepull

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// untagTimeout bounds the removal of a name, which moves no data.
const untagTimeout = time.Minute

// Push pushes the local image ref to a registry as target, with the login and
// the proxy a pull from there would use. The image has the name target only
// meanwhile.
func (p *Puller) Push(ctx context.Context, driver runtime.Driver, ref, target string) error {
	pusher, pushes := driver.(runtime.ImagePusher)
	tagger, tags := driver.(runtime.ImageTagger)
	if !pushes || !tags {
		return errors.New("this node's runtime cannot push images")
	}
	if err := tagger.TagImage(ctx, ref, target); err != nil {
		return fmt.Errorf("name the image %s: %w", target, err)
	}
	if remover, ok := driver.(runtime.ImageRemover); ok {
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), untagTimeout)
			defer cancel()
			if err := remover.RemoveImage(ctx, target); err != nil {
				p.cfg.Log.Warn("the name of a pushed image stays on the node", "image", target, "err", err)
			}
		}()
	}
	return pusher.PushImage(p.pullContext(ctx, driver, Options{NodeProxy: true}), target)
}
