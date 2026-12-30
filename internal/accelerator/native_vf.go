package accelerator

// Native VFs are scheduled as exclusive devices, not as quotas on a
// shared device. Only a vendor that declares the hardware path may use it.
type nativeVFPolicy struct {
	runtimes []string
	parent   func(vendor, name, arch string, memory int64) bool
	counts   []int
}

// NativeVFRuntimeMismatch checks the stricter host contract for a VF.
// An undeclared vendor cannot grant native slices.
func NativeVFRuntimeMismatch(vendor string, host HostRuntime) *RuntimeMismatch {
	spec, ok := vendorSpecOf(vendor)
	if !ok || spec.nativeVF == nil {
		return &RuntimeMismatch{Vendor: vendor, Actual: host, RequiredDrivers: []string{NoRuntime}}
	}
	spec.runtimes = spec.nativeVF.runtimes
	return spec.runtimeMismatch(vendor, host)
}

// NativeVFCounts lists the supported equal splits for a physical device.
func NativeVFCounts(vendor, name, arch string, memory int64) []int {
	spec, ok := vendorSpecOf(vendor)
	if !ok || spec.nativeVF == nil || spec.nativeVF.parent == nil || !spec.nativeVF.parent(vendor, name, arch, memory) {
		return nil
	}
	return append([]int(nil), spec.nativeVF.counts...)
}
