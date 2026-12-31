package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

// Kubernetes serializes round-thousand resource quantities as "1k", "4k", etc.
// Node Capacity/Allocatable readers must parse Quantity notation rather than
// falling back to 0 via strconv.Atoi (docs/dev/runtime-diagnostics.md).
func TestCardPoolParsesKubernetesQuantityNotation(t *testing.T) {
	t.Run("plain device plugin freeCount parses k suffix", func(t *testing.T) {
		r := newRig(t, 2)
		r.srv.SetAllocatable(testNode, resNVIDIAGPU, "1k")
		free, err := r.d.cards.freeCount(context.Background(), resNVIDIAGPU)
		if err != nil {
			t.Fatalf("freeCount: %v", err)
		}
		if free != 1000 {
			t.Fatalf("freeCount = %d, want 1000", free)
		}
	})

	t.Run("plain plugin holdPod sets equal Requests and Limits", func(t *testing.T) {
		r := newRig(t, 2)
		pod := r.d.cards.holdPod("hold-1", resNVIDIAGPU)
		res := pod.Spec.Containers[0].Resources
		if res.Requests[resNVIDIAGPU] != "1" || res.Limits[resNVIDIAGPU] != "1" {
			t.Fatalf("holdPod resources = req:%v lim:%v, want equal Requests and Limits", res.Requests, res.Limits)
		}
	})

	t.Run("classifyHAMi parses k suffix capacity matching shares", func(t *testing.T) {
		// 2 cards × 500 shares = 1000, which Kubernetes canonicalizes as "1k".
		r := newRig(t, 2)
		entries := []map[string]any{
			{"id": "GPU-a", "count": 500, "devmem": 46068, "devcore": 100, "type": "NVIDIA L20", "mode": "hami-core", "health": true},
			{"id": "GPU-b", "count": 500, "devmem": 46068, "devcore": 100, "type": "NVIDIA L20", "mode": "hami-core", "health": true},
		}
		raw, _ := json.Marshal(entries)
		r.srv.SetCapacity(testNode, resNVIDIAGPU, "1k", "1k")
		r.srv.SetNodeAnnotation(testNode, "hami.io/node-nvidia-register", string(raw))
		v, err := r.d.cards.refresh(context.Background())
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if v.mode != modeHAMi || v.shared != "" {
			t.Fatalf("view = mode:%v shared:%q, want modeHAMi with no refusal", v.mode, v.shared)
		}
	})

	t.Run("classifyACK parses k suffix memory and core quantities", func(t *testing.T) {
		// 2 cards × 500 GiB = 1000 GiB ("1k"), core = 1000 ("1k").
		r := newRig(t, 2)
		r.srv.SetCapacity(testNode, resNVIDIAGPU, "2", "0")
		r.srv.SetCapacity(testNode, resACKMem, "1k", "1k")
		r.srv.SetCapacity(testNode, resACKCount, "2", "2")
		r.srv.SetCapacity(testNode, resACKCore, "1k", "1k")
		v, err := r.d.cards.refresh(context.Background())
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if v.mode != modeACK || v.ack == nil || v.ack.cardGiB != 500 || !v.ack.core {
			t.Fatalf("view = %+v ack=%+v, want modeACK cardGiB=500 core=true", v, v.ack)
		}
	})

	t.Run("classify detects time-slicing when capacity uses k suffix", func(t *testing.T) {
		r := newRig(t, 2)
		r.srv.SetCapacity(testNode, resNVIDIAGPU, "1k", "1k")
		v, err := r.d.cards.refresh(context.Background())
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if v.mode != modeFractional || v.shared == "" {
			t.Fatalf("view = mode:%v shared:%q, want modeFractional for 1k replicas on 2 cards", v.mode, v.shared)
		}
	})

	t.Run("classify ignores zero-quantity shared resource written as 0m", func(t *testing.T) {
		r := newRig(t, 2)
		r.srv.SetCapacity(testNode, resNVIDIAGPU, "2", "2")
		r.srv.SetCapacity(testNode, "nvidia.com/mig-1g.5gb", "0m", "0m")
		v, err := r.d.cards.refresh(context.Background())
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if v.mode != modePlugin || v.shared != "" {
			t.Fatalf("view = mode:%v shared:%q, want modePlugin", v.mode, v.shared)
		}
	})

	t.Run("classifyHAMi treats 0m capacity as plugin not running", func(t *testing.T) {
		r := newRig(t, 2)
		r.srv.SetCapacity(testNode, resNVIDIAGPU, "0m", "0m")
		r.srv.SetNodeAnnotation(testNode, "hami.io/node-nvidia-register", twoCardRegistration)
		v, err := r.d.cards.refresh(context.Background())
		if err != nil {
			t.Fatalf("refresh: %v", err)
		}
		if v.mode != modeFractional || fmt.Sprint(v.shared) == "" {
			t.Fatalf("view = mode:%v shared:%q, want modeFractional", v.mode, v.shared)
		}
	})
}
