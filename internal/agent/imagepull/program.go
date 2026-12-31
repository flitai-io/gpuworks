package imagepull

import (
	"context"
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/runtime/udocker/native"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Program is what an image runs by itself, read from whichever of cands answers
// first, over the path a pull by driver takes and with its logins. It downloads
// no layer.
func (p *Puller) Program(ctx context.Context, driver runtime.Driver, cands []proto.ImagePullCandidate) (entrypoint, cmd []string, err error) {
	ctx, cancel := context.WithCancel(p.withLogins(ctx))
	defer cancel()
	client := native.NewClient()
	client.HTTP.Transport.(*http.Transport).Proxy = p.routeFor(ctx, driver).Proxy
	defer client.HTTP.CloseIdleConnections()
	refs, plain := programRefs(ctx, driver, cleaned(cands))
	client.Insecure = func(host string) bool { return plain[host] || native.InsecureRegistry(host) }

	type answer struct {
		ref    native.Ref
		config native.ImageConfig
		err    error
	}
	answers := make(chan answer, len(refs))
	for _, ref := range refs {
		go func() {
			config, err := client.ImageConfig(ctx, ref)
			answers <- answer{ref, config, err}
		}()
	}
	var failures []string
	for range refs {
		a := <-answers
		if a.err == nil {
			return a.config.Entrypoint, a.config.Cmd, nil
		}
		failures = append(failures, a.ref.Registry+"/"+a.ref.Remote+": "+a.err.Error())
	}
	return nil, nil, &AllFailedError{Failures: failures}
}

// programRefs is where to read cands: Docker Hub's also from the mirrors the
// runtime has for it. plain are the mirrors it reaches without TLS.
func programRefs(ctx context.Context, driver runtime.Driver, cands []proto.ImagePullCandidate) (refs []native.Ref, plain map[string]bool) {
	var mirrors []string
	if mirrored, ok := driver.(runtime.HubMirrorer); ok {
		mirrors = mirrored.HubMirrors(ctx)
	}
	plain = map[string]bool{}
	for _, c := range cands {
		ref := native.ParseRef(c.Ref)
		refs = append(refs, ref)
		if !ref.OnDockerHub() {
			continue
		}
		for _, mirror := range mirrors {
			scheme, host, _ := strings.Cut(strings.TrimSuffix(mirror, "/"), "://")
			at := ref
			at.Registry, plain[host] = host, scheme == "http"
			refs = append(refs, at)
		}
	}
	return refs, plain
}

func (p *Puller) withLogins(ctx context.Context) context.Context {
	if p.cfg.Auth == nil {
		return ctx
	}
	return runtime.WithRegistryAuth(ctx, p.cfg.Auth())
}
