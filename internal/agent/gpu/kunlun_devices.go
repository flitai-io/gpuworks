package gpu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"gpuworks.ai/gpuworks/internal/accelerator"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Runtime injection verifies the native device identities before granting the
// scheduled devices to the container. Probe and telemetry stay in kunlun.go;
// the optional multi-node transport extension stays in kunlun_runtime.go.
// A caller that does not say which container runtime will start the workload
// gets no assumption made for it: Kunlun's contract is driver-specific, so
// naming one here would authorize a host this backend has not been verified
// on. gpu.ResolveInjection reaches the seams below instead.
func (p *KunlunProber) RuntimeInjection(indexes []int) RuntimeInjection {
	return p.RuntimeInjectionForDriver(indexes, agentruntime.Target{})
}
func (p *KunlunProber) RuntimeInjectionForDriver(indexes []int, target agentruntime.Target) RuntimeInjection {
	return p.runtimeInjectionForDriver(context.Background(), indexes, target, 1)
}
func (p *KunlunProber) runtimeInjectionForDriver(ctx context.Context, indexes []int, target agentruntime.Target, nodes int) RuntimeInjection {
	if len(indexes) == 0 {
		return RuntimeInjection{}
	}
	fail := func(s string) RuntimeInjection {
		return rejectedInjection(proto.RuntimeFailure{Code: proto.ErrorAcceleratorDeviceUnavailable, Vendor: p.Vendor()}, s)
	}
	if err := ctx.Err(); err != nil {
		return fail(err.Error())
	}
	actual := accelerator.HostRuntime{OS: runtime.GOOS, Arch: runtime.GOARCH, Driver: target.Name}
	if p.platform != nil {
		actual = p.platform()
		actual.Driver = target.Name
	}
	if err := RuntimeRequirementError(p.Vendor(), actual); err != nil {
		return rejectedInjection(err.Failure, err.Error())
	}

	inv, e := p.inventoryWithFreshness(ctx, true)
	if e != nil {
		return rejectedInjection(proto.RuntimeFailure{Code: proto.ErrorAcceleratorInventoryUnavailable, Vendor: p.Vendor()}, "cannot verify Kunlun inventory: "+e.Error())
	}
	cards := map[int]kunlunCard{}
	managedPaths := make([]string, 0, len(inv.Cards)+1)
	for _, c := range inv.Cards {
		if n, err := strconv.Atoi(c.Minor); err == nil && n >= 0 && n < 255 {
			managedPaths = append(managedPaths, "/dev/xpu"+strconv.Itoa(n))
		}
		if c.invalid != "" {
			continue
		}
		n, _ := strconv.Atoi(c.Minor)
		cards[n] = c
	}
	managedPaths = append(managedPaths, "/dev/xpuctrl")
	// Probe publishes a new immutable map. Retain one generation for all
	// selected cards without holding its publication lock during filesystem I/O.
	previous := p.seen.all()
	env := map[string]string{}
	var devices []agentruntime.Device
	seen := map[int]bool{}
	for _, n := range indexes {
		c, ok := cards[n]
		if !ok || seen[n] {
			return fail("invalid or duplicate Kunlun device selection")
		}
		// PCIe and OAM are P800 form factors with the same KL3 device
		// injection contract. Keep the explicit model and architecture gate;
		// the PCI identity and character-device checks below still apply.
		name := strings.TrimSpace(c.Name)
		p800 := strings.EqualFold(name, "P800 PCIe") || strings.EqualFold(name, "P800 OAM")
		parent, err := p.kunlunVFParent(c, inv)
		if err != nil {
			return fail(err.Error())
		}
		vf := parent != ""
		if vf {
			if target.View != agentruntime.ViewGranted || accelerator.NativeVFRuntimeMismatch(p.Vendor(), actual) != nil || len(indexes) != 1 || nodes > 1 {
				return fail("P800 OAM VF requires one locally allocated VF on Docker")
			}
			env["GPUWORKS_XPU_VF_BDF"] = c.BDF
			env["GPUWORKS_XPU_VF_BYTES"] = strconv.FormatInt(kunlunMemoryBytes(c.Total), 10)
		} else if !p800 || !strings.EqualFold(strings.TrimSpace(c.Arch), "KL3") {
			return fail("Kunlun device is not a supported P800 PCIe or OAM/KL3")
		}
		if code := c.healthCode(); !accelerator.HealthSchedulable(accelerator.HealthLevel(code)) {
			return fail(fmt.Sprintf("selected Kunlun card %d is not healthy: %s", n, code))
		}
		seen[n] = true
		old, had := previous[n]
		if !had {
			return fail("Kunlun injection requires a successful probe baseline")
		}
		if old.Ownership == accelerator.CardHeldElsewhere || old.UUID != c.UUID || old.PCIeBDF != c.BDF || old.PhysicalFunctionBDF != parent || (old.Name == kunlunOAMVF) != vf ||
			(vf && (!old.Healthy || old.MemoryTotalBytes != kunlunMemoryBytes(c.Total))) {
			return fail("Kunlun device identity changed since probe")
		}
		node, err := p.verifyKunlunDevice(c.BDF, n, vf)
		if err != nil {
			return fail(err.Error())
		}
		devices = append(devices, agentruntime.Device{Path: node, Access: agentruntime.DeviceAccessAll})
	}
	if err := p.verifyKunlunControl(); err != nil {
		return fail(err.Error())
	}
	if err := ctx.Err(); err != nil {
		return fail(err.Error())
	}
	devices = append(devices, agentruntime.Device{Path: "/dev/xpuctrl", Access: agentruntime.DeviceAccessAll})
	visible := compactVisibleDevices(len(indexes))
	env["XPU_VISIBLE_DEVICES"], env["CUDA_VISIBLE_DEVICES"] = visible, visible
	return RuntimeInjection{
		ClearEnv: []string{"XPU_VISIBLE_DEVICES", "CUDA_VISIBLE_DEVICES"},
		Env:      env,
		Grant: agentruntime.DeviceGrant{
			// The plain runtime, so that a node whose default runtime
			// injects another vendor's devices cannot add them.
			RuntimeClass: agentruntime.PlainRuntimeClass,
			Devices:      devices,
			Replaces:     agentruntime.Replaced{Devices: managedPaths},
		},
	}
}

// verifyKunlunDevice binds the inventory identity to the driver mapping and
// the actual character device. No container resources are published here.
func (p *KunlunProber) verifyKunlunDevice(bdf string, n int, vf bool) (string, error) {
	// Confirm the XML minor is bound to this PCI device in the native driver.
	base := "/sys/bus/pci/devices/" + bdf
	vendorPath := base + "/vendor"
	vendor, e := p.read(vendorPath)
	if e != nil {
		return "", fmt.Errorf("cannot read Kunlun PCI vendor at %s: %w", vendorPath, e)
	}
	// A dedicated vendor ID suffices on PCIe. For a shared PCI vendor
	// such as Baidu, require the device ID from the very same BDF.
	if vf || !accelerator.SysfsVendorIs(p.Vendor(), string(vendor)) {
		devicePath := base + "/device"
		device, err := p.read(devicePath)
		if err != nil {
			return "", fmt.Errorf("cannot read Kunlun PCI device ID at %s: %w", devicePath, err)
		}
		valid := accelerator.SysfsPCIDeviceIs(p.Vendor(), string(vendor), string(device))
		if vf {
			valid = p.kunlunOAMVFIdentity(base, string(vendor), string(device))
		}
		if !valid {
			return "", fmt.Errorf("unrecognized Kunlun PCI identity at %s: vendor %q, device %q", bdf, strings.TrimSpace(string(vendor)), strings.TrimSpace(string(device)))
		}
	}
	node := "/dev/xpu" + strconv.Itoa(n)
	dev, e := p.read(filepath.Join(base, "kunlun", filepath.Base(node), "dev"))
	if e != nil {
		return "", errors.New("Kunlun sysfs device mapping unavailable")
	}
	parts := strings.Split(strings.TrimSpace(string(dev)), ":")
	if len(parts) != 2 || parts[1] != strconv.Itoa(n) {
		return "", errors.New("Kunlun sysfs minor mismatch")
	}
	major, majorErr := strconv.Atoi(parts[0])
	if majorErr != nil || major <= 0 {
		return "", errors.New("Kunlun sysfs major invalid")
	}
	st, e := p.inspect(node)
	if e != nil || st.Mode()&os.ModeCharDevice == 0 {
		return "", errors.New("Kunlun character device unavailable: " + node)
	}
	if e := verifyKunlunRdev(st, major, n); e != nil {
		return "", e
	}
	return node, nil
}

func (p *KunlunProber) verifyKunlunControl() error {
	st, e := p.inspect("/dev/xpuctrl")
	if e != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("Kunlun control device unavailable")
	}
	control, err := p.read("/sys/class/kunlun/xpuctrl/dev")
	if err != nil {
		return errors.New("Kunlun control sysfs mapping unavailable")
	}
	parts := strings.Split(strings.TrimSpace(string(control)), ":")
	if len(parts) != 2 || parts[1] != "255" {
		return errors.New("Kunlun control sysfs mapping invalid")
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major <= 0 {
		return errors.New("Kunlun control sysfs major invalid")
	}
	if err = verifyKunlunRdev(st, major, 255); err != nil {
		return err
	}
	return nil
}

func verifyKunlunRdev(info os.FileInfo, major, minor int) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot inspect Kunlun character device identity")
	}
	dev := uint64(st.Rdev)
	actualMajor := ((dev >> 8) & 0xfff) | ((dev >> 32) & 0xfffff000)
	if actualMajor != uint64(major) || unixMinor(dev) != uint64(minor) {
		return fmt.Errorf("Kunlun character device major/minor mismatch")
	}
	return nil
}
