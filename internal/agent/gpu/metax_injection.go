package gpu

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// metaxControlDevice is the node the MACA runtime opens before it touches a
// card. Measured on an eight-card MXC550 host (2026-12-12, single card) and a
// two-card MXN260 host (2026-12-29, single non-zero card and two-card MCCL
// AllReduce): a container given /dev/mxcd and only the granted cards' DRM
// render nodes sees exactly those cards, cannot open unselected cards, and
// completes multi-rank MCCL collectives cleanly under the plain Docker runtime.
const metaxControlDevice = "/dev/mxcd"

// metaxVisibleDevices is the environment key the MACA runtime reads to pick
// the cards a container gets. The vendor definition declares it as a card
// selection key (ADR 0129 decision 8); the image's cu-bridge reads
// CUDA_VISIBLE_DEVICES for the same cards, so the grant writes both.
const metaxVisibleDevices = "MACA_VISIBLE_DEVICES"

var _ DriverAwareInjector = (*MetaXProber)(nil)

// RuntimeInjection has no runtime to ask for: a caller that does not say
// which container runtime will start the workload gets nothing granted, the
// same as Kunlun and Iluvatar. gpu.ResolveInjection reaches
// RuntimeInjectionForDriver instead.
func (p *MetaXProber) RuntimeInjection(indexes []int) RuntimeInjection {
	return p.RuntimeInjectionForDriver(indexes, agentruntime.Target{})
}

// RuntimeInjectionForDriver implements DriverAwareInjector. Docker passes
// only the granted render nodes, so MACA enumerates the granted cards 0..N-1
// inside the container; a runtime that sees the host's whole /dev keeps the
// host's own numbers.
//
// Every requested card must be unique and non-negative, must still be the card
// the probe saw at that index, must be healthy, and must have a verified sysfs
// DRM render character device alongside /dev/mxcd. Any shortfall refuses the
// whole grant, with no partial devices, environment or mounts.
func (p *MetaXProber) RuntimeInjectionForDriver(indexes []int, target agentruntime.Target) RuntimeInjection {
	if len(indexes) == 0 {
		return RuntimeInjection{}
	}
	fail := func(code, reason string) RuntimeInjection {
		return rejectedInjection(proto.RuntimeFailure{Code: code, Vendor: p.Vendor()}, reason)
	}
	actual := accelerator.HostRuntime{OS: runtime.GOOS, Arch: runtime.GOARCH, Driver: target.Name}
	if p.platform != nil {
		actual = p.platform()
		actual.Driver = target.Name
	}
	if err := RuntimeRequirementError(p.Vendor(), actual); err != nil {
		return rejectedInjection(err.Failure, err.Error())
	}
	selectedSet := make(map[int]bool, len(indexes))
	hostVisible := make([]string, 0, len(indexes))
	for _, index := range indexes {
		if index < 0 {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("invalid MetaX device index %d", index))
		}
		if selectedSet[index] {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("duplicate MetaX device index %d", index))
		}
		selectedSet[index] = true
		hostVisible = append(hostVisible, strconv.Itoa(index))
	}
	visible := ""
	switch target.View {
	case agentruntime.ViewGranted:
		visible = compactVisibleDevices(len(indexes))
	case agentruntime.ViewHost:
		visible = strings.Join(hostVisible, ",")
	default:
		return fail(proto.ErrorAcceleratorDeviceUnavailable, "MetaX injection requires a known runtime device view")
	}
	out, err := p.exec(context.Background(), "-L")
	if err != nil {
		return fail(proto.ErrorAcceleratorInventoryUnavailable, "cannot verify MetaX device inventory: mx-smi: "+err.Error())
	}
	cards, valid := validatedMetaXList(out)
	if !valid || len(cards) == 0 {
		return fail(proto.ErrorAcceleratorInventoryUnavailable, "cannot verify MetaX device inventory: mx-smi listed no usable cards")
	}
	byIndex := make(map[int]proto.GPUInfo, len(cards))
	for _, card := range cards {
		byIndex[card.Index] = card
	}
	// A launch is verified against the probe that admitted the cards: without
	// a published baseline, or with an index the probe never listed, the
	// index may name a card the scheduler did not choose.
	previous := p.seen.all()
	if previous == nil {
		return fail(proto.ErrorAcceleratorDeviceUnavailable, "MetaX injection requires a successful probe baseline")
	}
	devices := make([]agentruntime.Device, 0, 1+len(indexes))
	devices = append(devices, agentruntime.Device{Path: metaxControlDevice, Access: agentruntime.DeviceAccessAll})
	renderSeen := make(map[string]bool, len(indexes))
	selectedNodes := make([]string, 0, 2*len(indexes))
	for _, index := range indexes {
		card, ok := byIndex[index]
		if !ok {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("MetaX device %d is absent from the mx-smi inventory", index))
		}
		expected, had := previous[index]
		if !had {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("MetaX device %d is absent from the probe baseline", index))
		}
		if expected.UUID != card.UUID || accelerator.NormalizeBDF(expected.PCIeBDF) != accelerator.NormalizeBDF(card.PCIeBDF) {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("MetaX index %d changed from %s at %s to %s at %s since probe", index, expected.UUID, expected.PCIeBDF, card.UUID, card.PCIeBDF))
		}
		if !accelerator.CardHealthy(card.Ownership, card.HealthStatus) {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("MetaX device %d is not available: %s", index, card.HealthStatus))
		}
		render, cardNodes, err := p.metaxCardNodes(card.PCIeBDF)
		if err != nil {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, "cannot verify MetaX device nodes of "+card.PCIeBDF+": "+err.Error())
		}
		if renderSeen[render] {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("duplicate MetaX DRM render node %s across selected cards", render))
		}
		renderSeen[render] = true
		devices = append(devices, agentruntime.Device{Path: render, Access: agentruntime.DeviceAccessAll})
		selectedNodes = append(selectedNodes, cardNodes...)
	}
	managed := make([]string, 0, 3+len(selectedNodes)+2*len(cards)+8)
	managed = append(managed, metaxControlDevice)
	managed = append(managed, p.metaxDRMPaths()...)
	managed = append(managed, selectedNodes...)
	for _, listed := range cards {
		if selectedSet[listed.Index] {
			continue
		}
		// Another card's device nodes are replaced among the workload's
		// mappings too, but collecting them is best effort: an unselected
		// bad card must not block the selected healthy cards' grant.
		managed = append(managed, p.metaxCardDRMNodes(listed.PCIeBDF)...)
	}
	if err := p.requireCharDevice(metaxControlDevice); err != nil {
		return fail(proto.ErrorAcceleratorDeviceUnavailable, "required MetaX control device is unavailable: "+metaxControlDevice+": "+err.Error())
	}
	return RuntimeInjection{
		ClearEnv: []string{metaxVisibleDevices, accelerator.EnvCUDAVisibleDevices},
		Env: map[string]string{
			metaxVisibleDevices:               visible,
			accelerator.EnvCUDAVisibleDevices: visible,
		},
		Grant: agentruntime.DeviceGrant{
			// The plain runtime, so that a node whose default runtime injects
			// another vendor's devices cannot add them.
			RuntimeClass: agentruntime.PlainRuntimeClass,
			Devices:      devices,
			Replaces:     agentruntime.Replaced{ToolkitRequest: true, Devices: metaxUniquePaths(managed)},
		},
	}
}

// requireCharDevice checks that path is a character device on the host.
func (p *MetaXProber) requireCharDevice(path string) error {
	info, err := p.inspect(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("not a character device")
	}
	return nil
}
