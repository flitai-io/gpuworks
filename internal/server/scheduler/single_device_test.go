package scheduler

import "testing"

func TestNativeVFNotWidened(t *testing.T) {
	node := NodeSnapshot{GPUs: []GPU{gpu(8, 24, true, 0), gpu(9, 24, true, 0)}}
	for i := range node.GPUs {
		node.GPUs[i].SingleDeviceOnly = true
	}
	req := Request{WeightBytes: 32 * giB, HeadCount: 32, GPUMemUtil: 0.9}
	if plans, _ := plan(req, node); len(plans) != 0 {
		t.Fatalf("widened across single-device grants: %+v", plans)
	}
	req.WeightBytes, req.AllowedTPs = giB, []int{2, 1}
	if plans, _ := plan(req, node); len(plans) != 1 || plans[0].TP != 1 {
		t.Fatalf("expected just the single-device option: %+v", plans)
	}
	for i := range node.GPUs {
		node.GPUs[i].SingleDeviceOnly = false
	}
	req.WeightBytes = 32 * giB
	if plans, _ := plan(req, node); len(plans) != 1 || plans[0].TP != 2 {
		t.Fatalf("lost the whole-card pair: %+v", plans)
	}
}
