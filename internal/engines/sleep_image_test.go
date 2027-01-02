package engines

import "testing"

func TestL2ReloadKnownBroken(t *testing.T) {
	for _, tc := range []struct {
		image string
		want  bool
	}{
		{"gpuworks/gpuworks-runner:cann9.1-910b-vllm0.26.0rc1-r2", true},
		{"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cann9.2-910b-vllm0.30.0rc2-r1", true},
		{"mirror.example:5000/project/gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r1-arm64", true},
		{"docker.io/gpuworks/gpuworks-runner:cann9.1-910b-vllm0.26.0rc1", true},
		{"quay.io/gpuworks/gpuworks-runner@sha256:ea5010ffd7e431d1aaffeb1d708e847be397d21062a97fd4f628e911a8bd18df", true},
		{"quay.io/gpuworks/gpuworks-runner@sha256:955886489dcf9d17b462c9f514feca89b121e74b1bdebe4f88de9360bf775783", true},
		{"gpuworks/gpuworks-runner:cann9.1-910b-vllm0.26.0rc1-r3", false},
		{"gpuworks/gpuworks-runner:cann9.2-910b-vllm0.30.0rc2-r2", false},
		{"gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r2", false},
		{"gpuworks/gpuworks-runner:cann9.1-a3-vllm0.26.0rc1-r2", false},
		{"gpuworks/gpuworks-runner:hggc13.0-vllm0.23.0-r2", false},
		{"quay.io/local/gpuworks-runner:cann9.1-910b-vllm0.26.0rc1-r2", false},
		{"mirror.example:5000/gpuworks/gpuworks-runner", false},
		{"", false},
	} {
		if got := L2ReloadKnownBroken(tc.image, ""); got != tc.want {
			t.Errorf("L2ReloadKnownBroken(%q) = %t, want %t", tc.image, got, tc.want)
		}
	}
}

func TestSleepAllocatorMissingOnlyForThePublishedPPURunner(t *testing.T) {
	const name = "gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1"
	const r1 = "@sha256:7101f82edb338dbb5657d8368b3e9e6b2fc517c2bd5ec278c62531c97bb94c5f"
	const r2 = "@sha256:75c80ecc486f43b03a7fce04fb0a22576c07036e1e3cc06be0db636d09c7e382"
	for _, ref := range []string{name, "docker.io/" + name, "quay.io/" + name, "registry.zstack.ai/" + name, "swr.cn-southwest-2.myhuaweicloud.com/" + name, "mirror.example.org/team/repacked" + r1} {
		if !SleepAllocatorMissing(ref) {
			t.Errorf("missed known runner %q", ref)
		}
	}
	for _, ref := range []string{"", "registry.example.org/" + name, name + "0", name + "-rebuild", name + r2, "gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r2"} {
		if SleepAllocatorMissing(ref) {
			t.Errorf("incorrectly rejected %q", ref)
		}
	}
}

func TestHygonWakeKnownBroken(t *testing.T) {
	const bad = "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r4"
	const digest = "sha256:f7126ace70e3cf628f398668903a34ad0678268c964947e9b72943f35c66ad57"
	const id = "sha256:615cf5a56b94a5c38a39bba8e950544cc4f0a4531795c529a99e66bc59fc3cfb"
	for _, tc := range []struct {
		image, imageID string
		want           bool
	}{
		{bad, "", true},
		{"mirror.example:5000/" + bad, "", true},
		{"custom/runner@" + digest, "", true},
		{"renamed:local", id, true},
		{"quay.io/other/gpuworks-runner:dtk26.04-vllm0.21.0-r4", "", false},
		{"gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r5", "", false},
		{bad + "-rebuilt", "", false},
		{"gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1", "", false},
	} {
		if got := HygonWakeKnownBroken(tc.image, tc.imageID); got != tc.want {
			t.Errorf("HygonWakeKnownBroken(%q, %q) = %v, want %v", tc.image, tc.imageID, got, tc.want)
		}
	}
}
