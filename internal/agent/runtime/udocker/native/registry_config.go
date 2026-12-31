package native

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxImageConfig bounds an image's configuration, a few kilobytes of JSON.
const maxImageConfig = 8 << 20

// ImageConfig reads the run defaults of ref from its registry: the manifest and
// the config blob, no layer.
func (c *Client) ImageConfig(ctx context.Context, ref Ref) (ImageConfig, error) {
	image, err := c.Resolve(ctx, ref)
	if err != nil {
		return ImageConfig{}, err
	}
	digest := image.Manifest.Config.Digest
	resp, err := c.get(ctx, ref, c.BlobURL(ref, digest), nil)
	if err != nil {
		return ImageConfig{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ImageConfig{}, &statusError{msg: fmt.Sprintf("image config %s: %s", digest, resp.Status), status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImageConfig))
	if err != nil {
		return ImageConfig{}, err
	}
	sum := sha256.Sum256(body)
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != strings.ToLower(digest) {
		return ImageConfig{}, fmt.Errorf("image config of %s is %s, not %s", ref.Local, got, digest)
	}
	return DecodeImageConfig(body)
}
