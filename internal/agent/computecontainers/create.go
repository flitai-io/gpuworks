package computecontainers

import (
	"context"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/ccguest"
	"gpuworks.ai/gpuworks/internal/agent/ccnet"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// The environment variables the platform sets in a container, besides the
// user's own.
const (
	envID         = "GPUWORKS_COMPUTE_CONTAINER_ID"
	envName       = "GPUWORKS_COMPUTE_CONTAINER_NAME"
	envGPUIndexes = "GPUWORKS_GPU_INDEXES"
	envVolumeDir  = ccguest.VolumeDirEnv
)

// checkLimits refuses a body that lacks one of the limits every compute
// container has.
func checkLimits(spec proto.ComputeContainer) error {
	if spec.CPUMillis <= 0 || spec.MemoryBytes <= 0 || spec.PidsLimit <= 0 || spec.ShmBytes <= 0 {
		return &failure{proto.ErrorComputeContainerStart, "the compute container lacks a CPU, memory, process or shared memory limit"}
	}
	return nil
}

// workload is the container of a compute container launched from image: the body's
// command, mounts and limits on the compute containers' network, the platform's
// variables, and its cards. staleGrant are the environment keys the previous
// container's grant set; granted are the ones this grant sets.
func (w *worker) workload(ctx context.Context, spec proto.ComputeContainer, image string, staleGrant []string) (cc runtime.WorkloadSpec, granted []string, err error) {
	mounts, err := w.m.mounts(ctx, spec, image)
	if err != nil {
		return cc, nil, err
	}
	w.m.access.Lock()
	access, err := w.m.ensureAccess(spec)
	w.m.access.Unlock()
	if err != nil {
		return cc, nil, &failure{proto.ErrorComputeContainerMount, "write the access files: " + err.Error()}
	}
	guest, err := w.m.guest.path()
	if err != nil {
		return cc, nil, &failure{proto.ErrorComputeContainerMount, "write the program that runs in the container: " + err.Error()}
	}
	entrypoint, cmd, err := launchOf(ctx, w.m.cfg.Driver(), spec, image)
	if err != nil {
		return cc, nil, err
	}
	w.setBound(w.m.boundOn(spec, mounts))
	cc = runtime.WorkloadSpec{
		Name:  ContainerName(spec.ID),
		Image: image,
		Env:   w.environment(spec),
		Mounts: append(mounts, runtime.Mount{Source: access, Target: proto.ComputeContainerAccessDir, ReadOnly: true},
			runtime.Mount{Source: guest, Target: ccguest.Path, ReadOnly: true}),
		ShmBytes:   spec.ShmBytes,
		Resources:  runtime.ResourceLimits{CPUMillis: spec.CPUMillis, MemoryBytes: spec.MemoryBytes, PidsLimit: spec.PidsLimit, OOMScoreAdj: ccguest.OOMScoreAdj},
		Network:    runtime.Network(ccnet.Network),
		Hostname:   hostname(spec),
		KeepStdin:  true,
		Labels:     w.labels(spec),
		Entrypoint: entrypoint,
		Cmd:        cmd,
	}
	if spec.HostNetwork != nil {
		w.m.useHostNetwork(ctx, &cc, *spec.HostNetwork)
	}
	if spec.Privileged {
		cc.DockerArgs = append(cc.DockerArgs, "--privileged")
		cc.Env[ccguest.DNSEnv] = w.m.nameservers(ctx)
	}
	granted, err = w.grant(&cc, spec, staleGrant)
	return cc, granted, err
}

// nameservers are the node's DNS servers, separated by commas.
func (m *Manager) nameservers(ctx context.Context) string {
	var list []string
	for _, addr := range ccnet.Resolvers(ctx, m.command(nil)) {
		list = append(list, addr.String())
	}
	return strings.Join(list, ",")
}

// environment is the node's proxy and time zone, the body's variables over
// them, and the platform's own over those. Access is deliberately not here: a
// commit keeps the environment, and it could not change while running.
func (w *worker) environment(spec proto.ComputeContainer) map[string]string {
	env := proxyEnv(w.m.cfg.Network())
	if tz := w.m.cfg.Timezone(); tz != "" {
		env["TZ"] = tz
	}
	maps.Copy(env, spec.Env)
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		env[key] = withLoopback(env[key])
	}
	indexes := make([]string, 0, len(spec.GPUIndexes))
	for _, i := range spec.GPUIndexes {
		indexes = append(indexes, strconv.Itoa(i))
	}
	env[envID] = spec.ID
	env[envName] = spec.Name
	env[envGPUIndexes] = strings.Join(indexes, ",")
	for _, mount := range spec.Mounts {
		if mount.Volume {
			env[envVolumeDir] = mount.Target
		}
	}
	return env
}

func (w *worker) labels(spec proto.ComputeContainer) map[string]string {
	labels := maps.Clone(w.m.cfg.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	labels[LabelComputeContainer] = spec.ID
	labels[LabelGeneration] = strconv.FormatInt(spec.Generation, 10)
	labels[LabelBinding] = strconv.FormatInt(spec.Binding, 10)
	return labels
}

// grant gives cc its cards through the node's device injection and returns
// the environment keys it added. staleGrant keys it did not set are blanked,
// since an image a rebind committed carries them.
func (w *worker) grant(cc *runtime.WorkloadSpec, spec proto.ComputeContainer, staleGrant []string) ([]string, error) {
	own := maps.Clone(cc.Env)
	switch {
	case w.m.cfg.GrantDevices != nil:
		if err := w.m.cfg.GrantDevices(cc, spec.GPUIndexes); err != nil {
			return nil, &failure{proto.ErrorComputeContainerDevices, err.Error()}
		}
	case len(spec.GPUIndexes) > 0:
		return nil, &failure{proto.ErrorComputeContainerDevices, "this agent cannot grant cards to a compute container"}
	}
	var granted []string
	for key, value := range cc.Env {
		if _, set := own[key]; !set && value != "" {
			granted = append(granted, key)
		}
	}
	slices.Sort(granted)
	for _, key := range staleGrant {
		_, set := cc.Env[key]
		// A key the grant switches off is left to the grant: stating it
		// would take the off value's place.
		if _, off := cc.Grant.OffEnv[key]; !set && !off {
			cc.Env[key] = ""
		}
	}
	return granted, nil
}

// create creates (and so starts) the compute container's container from image,
// recording it in the marker before it exists.
func (w *worker) create(ctx context.Context, driver runtime.Driver, spec proto.ComputeContainer, mk marker, image string) error {
	if err := checkLimits(spec); err != nil {
		return err
	}
	cc, granted, err := w.workload(ctx, spec, image, mk.GrantEnv)
	if err != nil {
		return err
	}
	cc.Mounts = withVolumes(cc.Mounts, mk.Volumes)
	w.report(spec, proto.ComputeContainerStatus{State: proto.ComputeContainerStarting}, 0, 0)
	if err := w.m.ensureNetworkFor(ctx, driver, spec); err != nil {
		return err
	}
	w.limitVolume(ctx, spec)
	next := mk
	next.Generation, next.Binding, next.Creating, next.Created = spec.Generation, spec.Binding, true, false
	next.Image, next.GrantEnv = image, granted
	next.Sources = w.boundDirs()
	next.GPUIndexes, next.GPUIdents = spec.GPUIndexes, spec.GPUIdents
	if err := w.m.writeMarker(w.id, next); err != nil {
		// Without the marker a restarted agent could not tell a container
		// that vanished from one never made.
		return &failure{proto.ErrorComputeContainerStart, "record the compute container's container: " + err.Error()}
	}
	if _, err := driver.Run(ctx, cc); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.m.forgetNetwork()
		// The marker keeps what the image carries of the last grant.
		next.Creating, next.GrantEnv = false, mk.GrantEnv
		if werr := w.m.writeMarker(w.id, next); werr != nil {
			w.m.log.Warn("compute container marker not updated", "compute_container", w.id, "err", werr)
		}
		return &failure{proto.ErrorComputeContainerStart, err.Error()}
	}
	w.m.refilter(ctx)
	next.Creating, next.Created, next.RebindImage = false, true, ""
	w.m.dropBindingImages(ctx, driver, &next, image)
	if err := w.m.writeMarker(w.id, next); err != nil {
		w.m.log.Warn("compute container marker not updated", "compute_container", w.id, "err", err)
	}
	w.restarted(spec) // a container just created is the start's own
	w.ran = true
	w.setExists(true)
	w.hold(&cardSet{idents: spec.GPUIdents, indexes: spec.GPUIndexes})
	return nil
}

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

var hostnameRest = regexp.MustCompile(`[^A-Za-z0-9]+`)

// hostname is the compute container's name, with what a hostname cannot hold replaced
// by "-"; a name with nothing left falls back to the ID.
func hostname(spec proto.ComputeContainer) string {
	if hostnamePattern.MatchString(spec.Name) {
		return spec.Name
	}
	name := strings.Trim(hostnameRest.ReplaceAllString(spec.Name, "-"), "-")
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	if name == "" {
		return spec.ID
	}
	return name
}

func proxyEnv(network proto.NetworkConfig) map[string]string {
	env := map[string]string{}
	for key, value := range map[string]string{"HTTP_PROXY": network.HTTPProxy, "HTTPS_PROXY": network.HTTPSProxy, "NO_PROXY": network.NoProxy} {
		if value = strings.TrimSpace(value); value != "" {
			env[key], env[strings.ToLower(key)] = value, value
		}
	}
	return env
}

// withLoopback is a NO_PROXY list that holds the loopback names.
func withLoopback(list string) string {
	var out []string
	seen := map[string]bool{}
	for _, entry := range append(strings.Split(list, ","), "localhost", "127.0.0.1", "::1") {
		entry = strings.TrimSpace(entry)
		if entry != "" && !seen[strings.ToLower(entry)] {
			seen[strings.ToLower(entry)] = true
			out = append(out, entry)
		}
	}
	return strings.Join(out, ",")
}

var zoneNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)

// hostTimezone is the node's IANA time zone name, "" when neither
// /etc/timezone nor /etc/localtime names one: a container otherwise runs in
// UTC whatever the host says.
func hostTimezone() string {
	if b, err := os.ReadFile("/etc/timezone"); err == nil {
		if name := strings.TrimSpace(string(b)); zoneNamePattern.MatchString(name) {
			return name
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		_, name, ok := strings.Cut(target, "zoneinfo/")
		name = strings.TrimPrefix(strings.TrimPrefix(name, "posix/"), "right/")
		if ok && zoneNamePattern.MatchString(name) {
			return name
		}
	}
	return ""
}
