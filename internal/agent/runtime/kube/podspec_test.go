package kube

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/runtime/kube/kubeapi"
)

func TestTranslateDockerArgs(t *testing.T) {
	tr, err := translateDockerArgs([]string{"--gpus", `"device=1,3"`, "--ipc=host", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK",
		"--shm-size=8g", "--group-add", "44", "-e", "A=b", "--network=host", "--device=/dev/infiniband"})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Env["NVIDIA_VISIBLE_DEVICES"] != "1,3" || tr.Env["A"] != "b" || tr.RuntimeClass != "nvidia" || !tr.HostIPC || tr.Privileged ||
		len(tr.CapAdd) != 1 || tr.CapAdd[0] != "IPC_LOCK" || tr.ShmBytes != 8<<30 || len(tr.Groups) != 1 || tr.Groups[0] != 44 ||
		!slices.Equal(tr.Devices, []string{"/dev/infiniband"}) {
		t.Fatalf("translation = %+v", tr)
	}
	tr, err = translateDockerArgs([]string{"--runtime", "ascend", "--pid", "host"})
	if err != nil || tr.RuntimeClass != "ascend" || !tr.HostPID || tr.Privileged {
		t.Fatalf("ascend translation = %+v, %v", tr, err)
	}
	for _, bad := range [][]string{{"--memory=1g"}, {"--network", "bridge"}, {"--gpus"}, {"-v", "relative:/x"}, {"-v", "/a:/b:z"}, {"-v", "/a"}, {"positional"}, {"--shm-size", "lots"}} {
		if _, err := translateDockerArgs(bad); err == nil {
			t.Fatalf("translateDockerArgs(%q) accepted", bad)
		}
	}
}

// TestOptionsThatMakeAPodPrivileged pins that --privileged is the only option
// that does by itself; a device node the pod cannot be handed is the driver's
// decision (Run).
func TestOptionsThatMakeAPodPrivileged(t *testing.T) {
	values := map[string]string{"--gpus": "all", "--device": "/dev/x", "--runtime": "nvidia", "--ipc": "private", "--pid": "host",
		"--ulimit": "nofile=65536", "--cap-add": "CHOWN", "--shm-size": "1g", "--security-opt": "no-new-privileges", "--network": "host",
		"--net": "host", "--group-add": "44", "-e": "A=b", "--env": "A=b", "-v": "/a:/b", "--volume": "/a:/b"}
	args := map[string][]string{"--privileged": {"--privileged"}}
	for option := range dockerOptionsWithValues {
		value, ok := values[option]
		if !ok {
			t.Fatalf("%s: give this test a value for it", option)
		}
		args[option] = []string{option, value}
	}
	var privileged []string
	for option, dockerArgs := range args {
		pod, err := instancePod(runtime.WorkloadSpec{Name: "x", Image: "img", DockerArgs: dockerArgs},
			podOptions{NodeName: "n", DeviceRequests: map[string]string{"example.com/x": "1"}})
		if err != nil {
			t.Fatalf("%s: %v", option, err)
		}
		if sc := pod.Spec.Containers[0].SecurityContext; sc != nil && sc.Privileged != nil && *sc.Privileged {
			privileged = append(privileged, option)
		}
	}
	slices.Sort(privileged)
	if want := []string{"--privileged"}; !slices.Equal(privileged, want) {
		t.Fatalf("options that make a pod privileged = %v, want %v", privileged, want)
	}
}

func TestInstancePod(t *testing.T) {
	spec := runtime.WorkloadSpec{
		Name: "gpuworks-0123456789ab", Image: "vllm/vllm-openai:v0.11", Entrypoint: []string{"vllm"}, Cmd: []string{"serve", "/model"},
		Env:        map[string]string{"Z": "1", "CUDA_VISIBLE_DEVICES": "0"},
		Mounts:     []runtime.Mount{{Source: "/opt/gpuworks/models/qwen", Target: "/model", ReadOnly: true}},
		DockerArgs: []string{"--gpus", `"device=2"`}, HostNetwork: true, ShmBytes: 1 << 30,
	}
	owner := &kubeapi.OwnerReference{APIVersion: "apps/v1", Kind: "DaemonSet", Name: DaemonSetName, UID: "ds"}
	pod, err := instancePod(spec, podOptions{Namespace: "gw", NodeName: "n1", RuntimeClass: "nvidia-cdi", PriorityClass: "gpuworks-inference", Owner: owner, Cards: []string{"GPU-2"}})
	if err != nil {
		t.Fatal(err)
	}
	s := pod.Spec
	c := s.Containers[0]
	if pod.Metadata.Name != spec.Name || pod.Metadata.Namespace != "gw" || pod.Metadata.Labels[LabelRole] != RoleInstance || pod.Metadata.Labels[LabelNode] != "n1" ||
		pod.Metadata.Annotations[AnnotationCards] != "GPU-2" || len(pod.Metadata.OwnerReferences) != 1 {
		t.Fatalf("metadata = %+v", pod.Metadata)
	}
	if s.NodeName != "n1" || s.RestartPolicy != "Never" || !s.HostNetwork || s.DNSPolicy != "ClusterFirstWithHostNet" ||
		s.RuntimeClassName == nil || *s.RuntimeClassName != "nvidia-cdi" || s.PriorityClassName != "gpuworks-inference" {
		t.Fatalf("spec = %+v", s)
	}
	if c.Name != ContainerName || c.Image != spec.Image || strings.Join(c.Command, " ") != "vllm" || strings.Join(c.Args, " ") != "serve /model" || c.SecurityContext != nil {
		t.Fatalf("container = %+v", c)
	}
	var env []string
	for _, e := range c.Env {
		env = append(env, e.Name+"="+e.Value)
	}
	if strings.Join(env, " ") != "CUDA_VISIBLE_DEVICES=0 NVIDIA_VISIBLE_DEVICES=2 Z=1" {
		t.Fatalf("env = %v", env)
	}
	if len(s.Volumes) != 2 || s.Volumes[0].HostPath.Path != "/opt/gpuworks/models/qwen" || !c.VolumeMounts[0].ReadOnly ||
		s.Volumes[1].EmptyDir == nil || s.Volumes[1].EmptyDir.Medium != "Memory" || s.Volumes[1].EmptyDir.SizeLimit != "1073741824" || c.VolumeMounts[1].MountPath != "/dev/shm" {
		t.Fatalf("volumes = %+v mounts = %+v", s.Volumes, c.VolumeMounts)
	}
	// No NVIDIA runtime class configured: the default runtime is NVIDIA's.
	pod, _ = instancePod(spec, podOptions{Namespace: "gw", NodeName: "n1"})
	if pod.Spec.RuntimeClassName != nil {
		t.Fatalf("runtime class without one configured = %v", *pod.Spec.RuntimeClassName)
	}
	spec.DockerArgs = []string{"--memory", "1g"}
	if _, err := instancePod(spec, podOptions{}); err == nil {
		t.Fatal("an untranslatable docker option was dropped")
	}
}

// Unlimited memlock grants IPC_LOCK. The NVIDIA runtime still exposes only
// the granted cards, so CUDA sees compact indexes inside the container.
func TestInstancePodMemlockKeepsContainerCUDAIndexes(t *testing.T) {
	spec := runtime.WorkloadSpec{
		DockerArgs: []string{"--ulimit", "memlock=-1:-1"},
		Grant:      runtime.DeviceGrant{ToolkitDevices: []int{4, 5}},
		Env:        map[string]string{"CUDA_VISIBLE_DEVICES": "0,1"},
	}
	want := map[string]string{"NVIDIA_VISIBLE_DEVICES": "4,5", "CUDA_VISIBLE_DEVICES": "0,1"}
	if got := podEnv(t, spec, podOptions{}); !maps.Equal(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

func TestInstancePodPrivilegedNVIDIAVisibility(t *testing.T) {
	const (
		firstUUID  = "GPU-11111111-2222-3333-4444-555555555555"
		secondUUID = "GPU-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		uuids      = firstUUID + "," + secondUUID
		cdiDevices = "nvidia.com/gpu=" + firstUUID + ",nvidia.com/gpu=" + secondUUID
	)
	for _, tc := range []struct {
		name        string
		args        []string
		grant       []int
		env         map[string]string
		uncovered   bool
		resolved    nvidiaVisibility
		wantResolve string
		wantEnv     map[string]string
	}{
		{
			name: "explicit privilege with memlock uses host indexes",
			args: []string{"--privileged", "--ulimit", "memlock=-1:-1"}, grant: []int{4, 5},
			env:     map[string]string{"CUDA_VISIBLE_DEVICES": "0,1"},
			wantEnv: map[string]string{"NVIDIA_VISIBLE_DEVICES": "4,5", "CUDA_VISIBLE_DEVICES": "4,5", "CUDA_DEVICE_ORDER": "PCI_BUS_ID"},
		},
		{
			name: "uncovered device and named CDI selection",
			args: []string{"--device=/dev/infiniband"}, grant: []int{5, 4}, uncovered: true,
			env:         map[string]string{"NVIDIA_VISIBLE_DEVICES": "all", "CUDA_VISIBLE_DEVICES": "0,1"},
			resolved:    nvidiaVisibility{Devices: cdiDevices},
			wantResolve: "5,4",
			wantEnv:     map[string]string{"NVIDIA_VISIBLE_DEVICES": cdiDevices, "CUDA_VISIBLE_DEVICES": "5,4", "CUDA_DEVICE_ORDER": "PCI_BUS_ID"},
		},
		{
			name: "resolver CUDA selection takes precedence",
			args: []string{"--privileged"}, grant: []int{4, 5},
			env:         map[string]string{"CUDA_VISIBLE_DEVICES": "0,1"},
			resolved:    nvidiaVisibility{Devices: "nvidia.com/gpu=all", CUDAVisible: uuids},
			wantResolve: "4,5",
			wantEnv:     map[string]string{"NVIDIA_VISIBLE_DEVICES": "nvidia.com/gpu=all", "CUDA_VISIBLE_DEVICES": uuids, "CUDA_DEVICE_ORDER": "PCI_BUS_ID"},
		},
		{
			name:    "UUIDs and explicit CUDA order",
			args:    []string{"--privileged", "--gpus", "device=" + uuids},
			env:     map[string]string{"CUDA_VISIBLE_DEVICES": "0,1", "CUDA_DEVICE_ORDER": "FASTEST_FIRST"},
			wantEnv: map[string]string{"NVIDIA_VISIBLE_DEVICES": uuids, "CUDA_VISIBLE_DEVICES": uuids, "CUDA_DEVICE_ORDER": "FASTEST_FIRST"},
		},
		{
			name:    "all cards without a CUDA mask",
			args:    []string{"--privileged", "--gpus=all"},
			wantEnv: map[string]string{"NVIDIA_VISIBLE_DEVICES": "all"},
		},
		{
			name:    "all cards with an explicit CUDA mask",
			args:    []string{"--privileged", "--gpus=all"},
			env:     map[string]string{"CUDA_VISIBLE_DEVICES": "2"},
			wantEnv: map[string]string{"NVIDIA_VISIBLE_DEVICES": "all", "CUDA_VISIBLE_DEVICES": "2"},
		},
		{
			name: "void hides all GPUs from CUDA",
			args: []string{"--privileged"}, grant: []int{4, 5},
			env:      map[string]string{"NVIDIA_VISIBLE_DEVICES": "void", "CUDA_VISIBLE_DEVICES": "0,1"},
			resolved: nvidiaVisibility{Devices: "nvidia.com/gpu=all", CUDAVisible: "4,5"},
			wantEnv:  map[string]string{"NVIDIA_VISIBLE_DEVICES": "void", "CUDA_VISIBLE_DEVICES": ""},
		},
		{
			name: "none hides all GPUs from CUDA",
			args: []string{"--privileged"}, grant: []int{4, 5},
			env:     map[string]string{"NVIDIA_VISIBLE_DEVICES": "none", "CUDA_VISIBLE_DEVICES": "0,1"},
			wantEnv: map[string]string{"NVIDIA_VISIBLE_DEVICES": "none", "CUDA_VISIBLE_DEVICES": ""},
		},
		{
			name:    "PPU workload keeps its visibility",
			args:    []string{"--privileged", "--device=/dev/alixpu_ppu10"},
			env:     map[string]string{"NVIDIA_VISIBLE_DEVICES": "void", "CUDA_VISIBLE_DEVICES": "0"},
			wantEnv: map[string]string{"NVIDIA_VISIBLE_DEVICES": "void", "CUDA_VISIBLE_DEVICES": "0"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := runtime.WorkloadSpec{
				DockerArgs: tc.args, Env: tc.env,
				Grant: runtime.DeviceGrant{ToolkitDevices: tc.grant},
			}
			opts := podOptions{UncoveredDevices: tc.uncovered}
			if tc.resolved != (nvidiaVisibility{}) {
				opts.NVIDIAVisible = func(v string) (nvidiaVisibility, error) {
					if tc.wantResolve == "" || v != tc.wantResolve {
						t.Fatalf("unexpected NVIDIAVisible(%q), expected selection %q", v, tc.wantResolve)
					}
					return tc.resolved, nil
				}
			}
			pod, err := instancePod(spec, opts)
			if err != nil {
				t.Fatal(err)
			}
			c := pod.Spec.Containers[0]
			if sc := c.SecurityContext; sc == nil || sc.Privileged == nil || !*sc.Privileged {
				t.Fatalf("expected privileged security context, got %+v", sc)
			}
			env := make(map[string]string, len(c.Env))
			for _, v := range c.Env {
				env[v.Name] = v.Value
			}
			if !maps.Equal(env, tc.wantEnv) {
				t.Fatalf("env = %v, want %v", env, tc.wantEnv)
			}
		})
	}
}

// TestInstancePodHygonShape: Hygon's injection (devices, a driver volume and
// the video group by name) becomes device plugin requests, a host path and a
// numeric supplementary group; devices the plugin does not serve refuse the
// pod rather than start it without its cards.
func TestInstancePodHygonShape(t *testing.T) {
	spec := runtime.WorkloadSpec{
		Name: "gpuworks-0123456789ab", Image: "img:1",
		DockerArgs: []string{"--device", "/dev/kfd:/dev/kfd:rwm", "--device", "/dev/dri/renderD128:/dev/dri/renderD128:rwm",
			"--volume", "/opt/hyhal:/opt/hyhal:ro", "--group-add", "video"},
	}
	groups := func(name string) (int64, error) {
		if name == "video" {
			return 39, nil
		}
		return 0, errors.New("no such group")
	}
	if _, err := instancePod(spec, podOptions{Namespace: "gw", NodeName: "n1", Group: groups}); err == nil || !strings.Contains(err.Error(), "device plugin") {
		t.Fatalf("devices the plugin does not serve = %v", err)
	}
	reqs := map[string]string{"gpuworks.ai/accelerator-0": "1", "gpuworks.ai/accelerator-shared": "1"}
	pod, err := instancePod(spec, podOptions{Namespace: "gw", NodeName: "n1", Group: groups, DeviceRequests: reqs})
	if err != nil {
		t.Fatal(err)
	}
	if r := pod.Spec.Containers[0].Resources; r.Limits["gpuworks.ai/accelerator-0"] != "1" || r.Requests["gpuworks.ai/accelerator-shared"] != "1" || r.Requests["cpu"] != "500m" {
		t.Fatalf("resources = %+v", r)
	}
	if pod.Spec.SecurityContext == nil || !slices.Equal(pod.Spec.SecurityContext.SupplementalGroups, []int64{39}) {
		t.Fatalf("pod security = %+v", pod.Spec.SecurityContext)
	}
	c := pod.Spec.Containers[0]
	if c.SecurityContext != nil {
		t.Fatalf("container security = %+v", c.SecurityContext)
	}
	if len(c.VolumeMounts) != 1 || c.VolumeMounts[0].MountPath != "/opt/hyhal" || !c.VolumeMounts[0].ReadOnly || pod.Spec.Volumes[0].HostPath.Path != "/opt/hyhal" {
		t.Fatalf("mounts = %+v, volumes %+v", c.VolumeMounts, pod.Spec.Volumes)
	}
	spec.DockerArgs = append(spec.DockerArgs, "--group-add", "render")
	if _, err := instancePod(spec, podOptions{Group: groups, DeviceRequests: reqs}); err == nil || !strings.Contains(err.Error(), "render") {
		t.Fatalf("unknown group = %v", err)
	}
	// A privileged workload sees every device already and asks for none.
	spec.DockerArgs = []string{"--privileged", "--device", "/dev/kfd"}
	if pod, err := instancePod(spec, podOptions{DeviceRequests: reqs}); err != nil || pod.Spec.Containers[0].Resources.Limits != nil {
		t.Fatalf("privileged = %+v, %v", pod.Spec.Containers[0].Resources, err)
	}
}

// The hold and instance pods take the PriorityClass the manifest renders for
// the cluster's namespace; a manifest that names none leaves the default.
func TestPodsTakeTheManifestsPriorityClass(t *testing.T) {
	for _, tc := range []struct{ given, want string }{
		{"gpuworks-inference-gw", "gpuworks-inference-gw"},
		{"", DefaultPriorityClass},
	} {
		d := New(Options{Namespace: "gw", NodeName: "n1", PodName: "agent-x", PriorityClass: tc.given})
		if got := d.cards.baseHoldPod("hold-0").Spec.PriorityClassName; got != tc.want {
			t.Errorf("hold pod with %q = %q, want %q", tc.given, got, tc.want)
		}
		if d.o.PriorityClass != tc.want {
			t.Errorf("instance pods with %q get %q, want %q", tc.given, d.o.PriorityClass, tc.want)
		}
	}
}
