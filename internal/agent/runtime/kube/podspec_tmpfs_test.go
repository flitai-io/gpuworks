package kube

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

func TestInstancePodRendersTmpfsMountsAsMemoryEmptyDir(t *testing.T) {
	spec := runtime.WorkloadSpec{
		Name:  "gpuworks-tmpfs-test",
		Image: "registry.example/engine:1",
		Tmpfs: []runtime.TmpfsMount{
			{Target: "/var/log/hylog", Options: "rw,nosuid,nodev,mode=1777"},
		},
	}
	pod, err := instancePod(spec, podOptions{Namespace: "gpuworks", NodeName: "node-1"})
	if err != nil {
		t.Fatal(err)
	}
	var foundVol, foundMount bool
	for _, v := range pod.Spec.Volumes {
		if v.Name == "tmpfs0" && v.EmptyDir != nil && v.EmptyDir.Medium == "Memory" {
			foundVol = true
		}
	}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == "tmpfs0" && m.MountPath == "/var/log/hylog" {
			foundMount = true
		}
	}
	if !foundVol || !foundMount {
		t.Fatalf("tmpfs volume/mount missing: volumes=%+v mounts=%+v", pod.Spec.Volumes, pod.Spec.Containers[0].VolumeMounts)
	}
}
