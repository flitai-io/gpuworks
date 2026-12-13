package appspec

import (
	"strconv"
	"strings"
)

// x-gpuworks.image_sources lists further references to the images an app
// runs: copies of them in other registries. A source is a copy of one
// image, not of every image the file names, so the platform keeps, for each
// image, only the sources that name it (ImageSourceNames): the same
// repository path below the registry host and the same tag or digest.
//
//	swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3
//	quay.io/gpuworks/app-finetune-trainer:0.3.3
//
// both name gpuworks/app-finetune-trainer:0.3.3 (a Docker Hub image) and
// neither names gpuworks/app-finetune:0.3.3.

// ImageSourceNames reports whether source is a copy of image: both
// references have the same repository path once the registry host is left
// out (a Docker Hub image of one segment is library/<name>; the path is
// compared in lower case, as a repository name is lowercase), and
//   - a source with a digest names an image with that digest (the image
//     may carry a tag too);
//   - a source with a tag (or neither, which is the tag latest) names an
//     image with that tag, with or without a digest; it never names an
//     image given by digest alone.
//
// A blank reference names nothing.
func ImageSourceNames(source, image string) bool {
	s, ok := splitImageRef(source)
	if !ok {
		return false
	}
	i, ok := splitImageRef(image)
	if !ok || s.path != i.path {
		return false
	}
	if s.digest != "" {
		return s.digest == i.digest
	}
	return s.tag == i.tag
}

// ImageSourcesFor is the file's image_sources that name image
// (ImageSourceNames), in the file's order; empty, never nil, when none
// does.
func (s *Spec) ImageSourcesFor(image string) []string {
	out := []string{}
	for _, src := range s.ImageSources {
		if ImageSourceNames(src, image) {
			out = append(out, src)
		}
	}
	return out
}

// ServiceImageOf is the image of one of the file's services that source
// names, "" when it names none of them. Such a source is still a copy the
// platform uses: for a workspace the app creates with the image it names.
func (s *Spec) ServiceImageOf(source string) string {
	for i := range s.Services {
		if img := s.Services[i].Image; img != "" && ImageSourceNames(source, img) {
			return img
		}
	}
	return ""
}

// sameRepositoryImage is the image of one of the file's services in the
// repository source names (whatever its tag or digest), "" when there is
// none.
func (s *Spec) sameRepositoryImage(source string) string {
	src, ok := splitImageRef(source)
	if !ok {
		return ""
	}
	for i := range s.Services {
		if img, ok := splitImageRef(s.Services[i].Image); ok && img.path == src.path {
			return s.Services[i].Image
		}
	}
	return ""
}

// imageRef is a reference split into what ImageSourceNames compares.
type imageRef struct {
	path, tag, digest string
}

// splitImageRef splits ref into its repository path below the registry
// host, its tag (latest when it has neither tag nor digest) and its digest.
func splitImageRef(ref string) (imageRef, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsAny(ref, " \t\n") {
		return imageRef{}, false
	}
	var out imageRef
	if at := strings.Index(ref, "@"); at >= 0 {
		ref, out.digest = ref[:at], strings.ToLower(ref[at+1:])
	}
	if slash, colon := strings.LastIndex(ref, "/"), strings.LastIndex(ref, ":"); colon > slash {
		ref, out.tag = ref[:colon], ref[colon+1:]
	}
	if out.tag == "" && out.digest == "" {
		out.tag = "latest"
	}
	host, rest, hasSlash := strings.Cut(ref, "/")
	switch {
	case !hasSlash:
		rest = "library/" + ref
	case strings.ContainsAny(host, ".:") || host == "localhost":
		if !strings.Contains(rest, "/") && (host == "docker.io" || host == "index.docker.io" || host == "registry-1.docker.io") {
			rest = "library/" + rest
		}
	default:
		rest = ref
	}
	if rest == "" || strings.HasSuffix(rest, "/") {
		return imageRef{}, false
	}
	out.path = strings.ToLower(rest)
	return out, true
}

// checkImageSources refuses a source in the repository of a service's
// image whose tag or digest names none of them (APP_IMAGE_SOURCE_MISMATCH):
// most likely the image's tag moved and the source's did not. A source of
// another repository is accepted: it may name an image the app runs as a
// workspace, and gpuworks app lint notes it.
func (p *parser) checkImageSources(spec *Spec) {
	for _, s := range p.sources {
		if spec.ServiceImageOf(s.ref) != "" {
			continue
		}
		if img := spec.sameRepositoryImage(s.ref); img != "" {
			p.add(s.node, s.path, CodeImageSourceMismatch, "image source "+strconv.Quote(s.ref)+" is in the repository of the image "+
				strconv.Quote(img)+" but names another tag or digest", "source", s.ref, "image", img)
		}
	}
}
