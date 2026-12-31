package gpu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"gpuworks.ai/gpuworks/internal/accelerator"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

const (
	marsControlDevice  = "/dev/htcd"
	marsVisibleDevices = "HPCC_VISIBLE_DEVICES"
	marsDeviceDir      = "/dev/dri"
	marsDRMByPathDir   = marsDeviceDir + "/by-path"
)

var (
	marsRenderNode  = regexp.MustCompile(`^renderD[0-9]+$`)
	marsPrimaryNode = regexp.MustCompile(`^card[0-9]+$`)
)

var _ DriverAwareInjector = (*MarsProber)(nil)

func (p *MarsProber) RuntimeInjection(indexes []int) RuntimeInjection {
	return p.RuntimeInjectionForDriver(indexes, agentruntime.Target{})
}

func (p *MarsProber) RuntimeInjectionForDriver(indexes []int, target agentruntime.Target) RuntimeInjection {
	if len(indexes) == 0 {
		return RuntimeInjection{}
	}
	actual := accelerator.HostRuntime{OS: runtime.GOOS, Arch: runtime.GOARCH, Driver: target.Name}
	if p.platform != nil {
		actual = p.platform()
		actual.Driver = target.Name
	}
	if err := RuntimeRequirementError(p.Vendor(), actual); err != nil {
		return rejectedInjection(err.Failure, err.Error())
	}
	return p.marsGrantForIndexes(indexes, target.View)
}

func (p *MarsProber) marsGrantForIndexes(indexes []int, view agentruntime.DeviceView) RuntimeInjection {
	fail := func(code, reason string) RuntimeInjection {
		return rejectedInjection(proto.RuntimeFailure{Code: code, Vendor: p.Vendor()}, reason)
	}
	selectedSet := make(map[int]bool, len(indexes))
	hostVisible := make([]string, 0, len(indexes))
	for _, index := range indexes {
		if index < 0 {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("invalid Mars device index %d", index))
		}
		if selectedSet[index] {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("duplicate Mars device index %d", index))
		}
		selectedSet[index] = true
		hostVisible = append(hostVisible, strconv.Itoa(index))
	}
	visible := ""
	switch view {
	case agentruntime.ViewGranted:
		visible = compactVisibleDevices(len(indexes))
	case agentruntime.ViewHost:
		visible = strings.Join(hostVisible, ",")
	default:
		return fail(proto.ErrorAcceleratorDeviceUnavailable, "Mars injection requires a known runtime device view")
	}
	out, err := p.exec(context.Background(), "-L")
	if err != nil {
		return fail(proto.ErrorAcceleratorInventoryUnavailable, "cannot verify Mars device inventory: ht-smi: "+err.Error())
	}
	cards, valid := validatedMarsList(out)
	if !valid || len(cards) == 0 {
		return fail(proto.ErrorAcceleratorInventoryUnavailable, "cannot verify Mars device inventory: ht-smi listed no usable cards")
	}
	byIndex := make(map[int]proto.GPUInfo, len(cards))
	for _, card := range cards {
		byIndex[card.Index] = card
	}
	previous := p.seen.all()
	if previous == nil {
		return fail(proto.ErrorAcceleratorDeviceUnavailable, "Mars injection requires a successful probe baseline")
	}
	devices := make([]agentruntime.Device, 0, 1+len(indexes))
	devices = append(devices, agentruntime.Device{Path: marsControlDevice, Access: agentruntime.DeviceAccessAll})
	renderSeen := make(map[string]bool, len(indexes))
	selectedNodes := make([]string, 0, 2*len(indexes))
	for _, index := range indexes {
		card, ok := byIndex[index]
		if !ok {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("Mars device %d is absent from the ht-smi inventory", index))
		}
		expected, had := previous[index]
		if !had {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("Mars device %d is absent from the probe baseline", index))
		}
		if expected.UUID != card.UUID || accelerator.NormalizeBDF(expected.PCIeBDF) != accelerator.NormalizeBDF(card.PCIeBDF) {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("Mars index %d changed from %s at %s to %s at %s since probe", index, expected.UUID, expected.PCIeBDF, card.UUID, card.PCIeBDF))
		}
		if !accelerator.CardHealthy(card.Ownership, card.HealthStatus) {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("Mars device %d is not available: %s", index, card.HealthStatus))
		}
		render, cardNodes, err := p.marsCardNodes(card.PCIeBDF)
		if err != nil {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, "cannot verify Mars device nodes of "+card.PCIeBDF+": "+err.Error())
		}
		if renderSeen[render] {
			return fail(proto.ErrorAcceleratorDeviceUnavailable, fmt.Sprintf("duplicate Mars DRM render node %s across selected cards", render))
		}
		renderSeen[render] = true
		devices = append(devices, agentruntime.Device{Path: render, Access: agentruntime.DeviceAccessAll})
		selectedNodes = append(selectedNodes, cardNodes...)
	}
	managed := make([]string, 0, 3+len(selectedNodes)+2*len(cards)+8)
	managed = append(managed, marsControlDevice)
	managed = append(managed, p.marsDRMPaths()...)
	managed = append(managed, selectedNodes...)
	for _, listed := range cards {
		if selectedSet[listed.Index] {
			continue
		}
		managed = append(managed, p.marsCardDRMNodes(listed.PCIeBDF)...)
	}
	if err := p.requireCharDevice(marsControlDevice); err != nil {
		return fail(proto.ErrorAcceleratorDeviceUnavailable, "required Mars control device is unavailable: "+marsControlDevice+": "+err.Error())
	}
	return RuntimeInjection{
		ClearEnv: []string{marsVisibleDevices, accelerator.EnvCUDAVisibleDevices},
		Env: map[string]string{
			marsVisibleDevices:                visible,
			accelerator.EnvCUDAVisibleDevices: visible,
		},
		Grant: agentruntime.DeviceGrant{
			RuntimeClass: agentruntime.PlainRuntimeClass,
			Devices:      devices,
			Replaces:     agentruntime.Replaced{ToolkitRequest: true, Devices: marsUniquePaths(managed)},
		},
	}
}

func (p *MarsProber) marsCardNodes(bdf string) (string, []string, error) {
	base := "/sys/bus/pci/devices/" + accelerator.NormalizeBDF(bdf)
	vendor, err := p.read(base + "/vendor")
	if err != nil || !accelerator.SysfsVendorIs(p.Vendor(), string(vendor)) {
		return "", nil, fmt.Errorf("PCI vendor cannot be verified")
	}
	entries, err := p.listDir(base + "/drm")
	if err != nil {
		return "", nil, fmt.Errorf("DRM inventory unavailable")
	}
	var render string
	var managed []string
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case marsRenderNode.MatchString(name):
			if render != "" {
				return "", nil, fmt.Errorf("ambiguous render nodes")
			}
			node := filepath.Join(marsDeviceDir, name)
			if err := p.verifyDeviceNode(filepath.Join(base, "drm", name), node); err != nil {
				return "", nil, err
			}
			render = node
			managed = append(managed, node)
		case marsPrimaryNode.MatchString(name):
			managed = append(managed, filepath.Join(marsDeviceDir, name))
		}
	}
	if render == "" {
		return "", nil, fmt.Errorf("no render node for this card")
	}
	return render, managed, nil
}

func (p *MarsProber) marsCardDRMNodes(bdf string) []string {
	base := "/sys/bus/pci/devices/" + accelerator.NormalizeBDF(bdf)
	entries, err := p.listDir(base + "/drm")
	if err != nil {
		return nil
	}
	var nodes []string
	for _, entry := range entries {
		name := entry.Name()
		if marsRenderNode.MatchString(name) || marsPrimaryNode.MatchString(name) {
			nodes = append(nodes, filepath.Join(marsDeviceDir, name))
		}
	}
	return nodes
}

func (p *MarsProber) marsDRMPaths() []string {
	paths := []string{marsDeviceDir, marsDRMByPathDir}
	if entries, err := p.listDir(marsDeviceDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if marsRenderNode.MatchString(name) || marsPrimaryNode.MatchString(name) {
				paths = append(paths, filepath.Join(marsDeviceDir, name))
			}
		}
	}
	if entries, err := p.listDir(marsDRMByPathDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if name == "" || name == "." || name == ".." {
				continue
			}
			paths = append(paths, filepath.Join(marsDRMByPathDir, name))
		}
	}
	return paths
}

func marsUniquePaths(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		cleaned := filepath.Clean(path)
		if cleaned == "." || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		out = append(out, cleaned)
	}
	sort.Strings(out)
	return out
}

func marsParseDev(raw string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("sysfs device mapping malformed")
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major <= 0 {
		return 0, 0, fmt.Errorf("sysfs major invalid")
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return 0, 0, fmt.Errorf("sysfs minor invalid")
	}
	return major, minor, nil
}

func (p *MarsProber) verifyDeviceNode(sysfsDir, node string) error {
	raw, err := p.read(filepath.Join(sysfsDir, "dev"))
	if err != nil {
		return fmt.Errorf("sysfs device mapping unavailable")
	}
	major, minor, err := marsParseDev(string(raw))
	if err != nil {
		return err
	}
	info, err := p.inspect(node)
	if err != nil {
		return fmt.Errorf("character device unavailable: %s", node)
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("not a character device: %s", node)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot inspect character device %s", node)
	}
	dev := uint64(st.Rdev)
	actualMajor := ((dev >> 8) & 0xfff) | ((dev >> 32) & 0xfffff000)
	if actualMajor != uint64(major) || unixMinor(dev) != uint64(minor) {
		return fmt.Errorf("character device major/minor mismatch: %s", node)
	}
	return nil
}

func (p *MarsProber) requireCharDevice(path string) error {
	info, err := p.inspect(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("not a character device")
	}
	return nil
}
