package appspec

import (
	"regexp"
	"strconv"

	"gopkg.in/yaml.v3"
)

// refusedServiceKeys explains the compose service keys the format does not
// take; any other key is refused with a generic reason.
var refusedServiceKeys = map[string]string{
	"expose":         "the platform assigns ports; use ${GPUWORKS_WEB_PORT:-...}",
	"networks":       "apps run in the host network on the platform; it sets the network",
	"network_mode":   "apps run in the host network on the platform; it sets the network",
	"depends_on":     "the platform starts the resident service and runs each job itself",
	"links":          "services reach each other through the host network",
	"healthcheck":    "declare x-gpuworks.web.health_path; the platform probes it",
	"restart":        "the platform restarts the resident service itself",
	"container_name": "the platform names the container",
	"env_file":       "list the variables in environment",
	"extends":        "an app is one self-contained file",
	"labels":         "the platform labels the container",
	"ipc":            "the platform does not share the host's IPC namespace; set shm_size for a larger /dev/shm (NCCL's shared-memory transport needs it)",
}

// deviceKeys ask compose for accelerators. A job may carry them so that
// `docker compose run` gives it GPUs; the platform's scheduler assigns the
// devices itself and ignores them.
var deviceKeys = map[string]bool{"deploy": true, "gpus": true, "devices": true, "runtime": true}

const serviceKeys = "image, command, entrypoint, environment, volumes, shm_size, privileged, profiles, ports, build, deploy, gpus, devices, runtime and x-gpuworks"

// serviceDraft is a service as read, with what the cross-checks need.
type serviceDraft struct {
	svc Service
	// job is true when the service is not resident: it has profiles or
	// x-gpuworks.job (a mismatch is reported once, not as a second resident).
	job bool
	// params says the job's parameters were read, so a variable can be
	// checked against them.
	params bool
	refs   []reference
	caps   capabilities
	// nodesBad says x-gpuworks.job.nodes did not read, so what depends on
	// the job spanning several nodes is not checked.
	nodesBad bool
	// paramAt is where each parameter is declared.
	paramAt map[string]position
}

// position is a node and its path, for a problem found after reading it.
type position struct {
	node *yaml.Node
	path string
}

func (p *parser) parseService(kv keyValue) *serviceDraft {
	kvs, ok := p.mapping(kv.value, kv.path)
	if !ok {
		return nil
	}
	d := &serviceDraft{svc: Service{Name: kv.key}, paramAt: map[string]position{}}
	fields := map[string]keyValue{}
	for _, f := range kvs {
		switch f.key {
		case "image", "command", "entrypoint", "environment", "volumes", "shm_size", "privileged", "x-gpuworks",
			"profiles", "ports", "build", "deploy", "gpus", "devices", "runtime":
			fields[f.key] = f
		default:
			p.refuse(f, refusedServiceKeys, "a service has only "+serviceKeys)
		}
	}
	if f, ok := fields["x-gpuworks"]; ok {
		d.caps = p.parseCapabilities(f)
	}
	profiles, hasProfiles := fields["profiles"]
	if hasProfiles {
		p.checkProfiles(profiles)
	}
	hasJob := d.caps.job != nil
	d.job = hasProfiles || hasJob
	switch {
	case hasProfiles && !hasJob:
		p.add(profiles.knode, profiles.path, CodeProfilesWithoutJob,
			"a service with profiles is a job and needs x-gpuworks.job (its GPUs and parameters)", "service", kv.key)
	case hasJob && !hasProfiles:
		p.add(d.caps.job.knode, d.caps.job.path, CodeJobWithoutProfiles,
			"a job needs compose profiles (profiles: [job]) so that `docker compose up` does not start it", "service", kv.key)
	}
	if hasJob {
		d.svc.Job = p.parseJob(d, *d.caps.job)
		d.params = d.svc.Job != nil
	}
	d.applyCapabilities(p)
	for _, f := range kvs {
		switch {
		case f.key == "ports":
			p.checkPorts(d, f)
		case f.key == "build":
			d.svc.IgnoredOnPlatform = append(d.svc.IgnoredOnPlatform, f.path)
		case deviceKeys[f.key]:
			p.checkDevices(d, f)
		}
	}
	if f, ok := fields["image"]; ok {
		if image, ok := p.scalar(f.value, f.path); ok {
			p.checkImage(f.value, f.path, image)
			d.svc.Image = image
		}
	} else {
		p.required(kv.value, kv.path, "image")
	}
	if f, ok := fields["entrypoint"]; ok {
		d.svc.Entrypoint = p.parseArgv(d, f)
	}
	if f, ok := fields["command"]; ok {
		d.svc.Command = p.parseArgv(d, f)
	}
	if f, ok := fields["environment"]; ok {
		p.parseEnvironment(d, f)
	}
	if f, ok := fields["volumes"]; ok {
		p.parseVolumes(d, f)
	}
	if f, ok := fields["shm_size"]; ok {
		p.parseShmSize(d, f)
	}
	if f, ok := fields["privileged"]; ok {
		// Accepted as a declared capability (CapPrivileged): the platform
		// runs the container privileged only when an administrator granted
		// it at import.
		d.svc.Privileged, _ = p.boolean(f.value, f.path)
	}
	if d.caps.labels != nil {
		p.parseVolumeLabels(d, *d.caps.labels)
	}
	p.checkReferences(d)
	p.refs = append(p.refs, d.refs...)
	return d
}

func (p *parser) checkProfiles(f keyValue) {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return
	}
	if len(items) == 0 {
		p.add(f.value, f.path, CodeProfilesInvalid, "profiles must name at least one profile")
		return
	}
	for i, item := range items {
		p.scalar(item, index(f.path, i))
	}
}

var portsRE = regexp.MustCompile(`^(127\.0\.0\.1:)?\$\{` + VarWebPort + `:-([0-9]{1,5})\}:\$\{` + VarWebPort + `:-([0-9]{1,5})\}$`)

const portsHelp = "; on the platform the containers use the host network and ports is ignored, it only publishes the web port under plain compose: " +
	`write exactly one entry "${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}", optionally prefixed with "127.0.0.1:"`

// checkPorts accepts the one ports entry that publishes the resident
// service's web port under plain compose.
func (p *parser) checkPorts(d *serviceDraft, f keyValue) {
	switch {
	case d.job:
		p.add(f.knode, f.path, CodePortsNotResident, "ports is accepted on the resident service only"+portsHelp, "service", d.svc.Name)
		return
	case d.svc.Web == nil:
		p.add(f.knode, f.path, CodePortsWithoutWeb, "ports needs x-gpuworks.web"+portsHelp, "service", d.svc.Name)
		return
	}
	items, ok := p.list(f.value, f.path)
	if !ok {
		return
	}
	if len(items) != 1 {
		p.add(f.value, f.path, CodePortsShape, "ports holds "+strconv.Itoa(len(items))+" entries"+portsHelp)
		return
	}
	item, path := items[0], index(f.path, 0)
	raw, ok := p.rawScalar(item, path)
	if !ok {
		return
	}
	m := portsRE.FindStringSubmatch(raw)
	if m == nil || m[2] != m[3] {
		p.add(item, path, CodePortsShape, strconv.Quote(raw)+" is not the accepted form"+portsHelp)
		return
	}
	if port, _ := strconv.Atoi(m[2]); port < 1 || port > 65535 {
		p.add(item, path, CodePortsShape, "port "+m[2]+" is out of range"+portsHelp)
		return
	}
	seg := segment{name: VarWebPort, hasDefault: true, def: m[2]}
	p.refs = append(p.refs, reference{seg: seg, path: path, node: item, field: fieldPorts})
	d.svc.IgnoredOnPlatform = append(d.svc.IgnoredOnPlatform, f.path)
}

// checkDevices accepts a device stanza on a job and refuses one on the
// resident service.
func (p *parser) checkDevices(d *serviceDraft, f keyValue) {
	if !d.job {
		p.add(f.knode, f.path, CodeDevicesOnResident,
			f.key+": the resident service gets no GPU; deploy, gpus, devices and runtime are accepted on jobs only", "key", f.key)
		return
	}
	if f.key == "deploy" {
		if !p.checkDeploy(f) {
			return
		}
	}
	d.svc.IgnoredOnPlatform = append(d.svc.IgnoredOnPlatform, f.path)
}

// checkDeploy accepts deploy.resources.reservations.devices and nothing else.
func (p *parser) checkDeploy(f keyValue) bool {
	good := true
	n, path := f.value, f.path
	for _, want := range []string{"resources", "reservations", "devices"} {
		kvs, ok := p.mapping(n, path)
		if !ok {
			return false
		}
		var next *keyValue
		for i, kv := range kvs {
			if kv.key == want {
				next = &kvs[i]
				continue
			}
			good = false
			p.add(kv.knode, kv.path, CodeDeployUnsupported,
				kv.key+": deploy holds only resources.reservations.devices (the platform places the app and sets its resources)", "key", kv.key)
		}
		if next == nil {
			p.required(n, path, want)
			return false
		}
		if want == "devices" {
			return good
		}
		n, path = next.value, next.path
	}
	return good
}
