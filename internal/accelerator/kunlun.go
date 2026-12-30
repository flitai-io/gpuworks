package accelerator

import "strings"

// KunlunSDKBinDir is the XRE SDK's CLI directory on the host.
const KunlunSDKBinDir = "/usr/local/xpu/bin"

// KunlunXDRDevice is the host character device BKCL needs across nodes.
const KunlunXDRDevice = "/dev/xdrdrv"

// KunlunRDMANICsEnv names the per-rank netdev list used by BKCL across hosts.
const KunlunRDMANICsEnv = "BKCL_RDMA_NICS"

const kunlunControlDevice = "/dev/xpuctrl"

// KunlunPrecheckCommand lists cards on an SSH target before agent installation.
// Intel also ships xpu-smi. Check for the driver and prefer the SDK's binary
// when both vendors' tools are installed.
const KunlunPrecheckCommand = `test -c ` + kunlunControlDevice + ` && {
  smi=` + KunlunSDKBinDir + `/xpu-smi
  if [ ! -x "$smi" ]; then smi=xpu-smi; fi
  cards="$("$smi" -L 2>/dev/null)" &&
  printf '%s\n' "$cards" | grep -E '^[[:space:]]*XPU[[:space:]]+[0-9]+:[[:space:]]+[^[:space:]]'
}`

// kunlunVendor is Kunlunxin. PCI identity measured 2026-10-28: P800
// 2057:3686 class 0x0780 bound to kunlun, eight cards on each of two hosts
// (the node11 and node12 captures in internal/agent/gpu/testdata).
var kunlunVendor = vendorSpec{
	id:            VendorKunlunxin,
	brand:         "Kunlunxin",
	frameworks:    []string{"xre"},
	named:         either(contains("kunlunxin", "kunlun"), exactly("xre")),
	precedence:    10,
	namePrefixes:  []string{"kunlunxin"},
	domestic:      true,
	modelNameHint: matchesPattern(`(?i)(?:^|[^a-z0-9])(?:p800)(?:[^a-z0-9]|$)`),

	// xpu-smi is not a detectCommand: Intel uses that name too.
	tool:           "xpu-smi -q -x",
	controlDevices: []string{kunlunControlDevice},
	pciID:          0x2057,
	// The kunlun module (srcversion 1DB8DA7FA267CFE834457B8) lists these
	// device aliases. Other Baidu devices share 1d22; see testdata/kunlun-p800.modinfo.
	pciAliases: map[uint32]map[uint32][]PCISubsystem{0x1d22: {
		0x3686: {{1, 1}, {3, 1}}, 0x3687: {{1, 1}}, 0x3688: {{1, 1}}, 0x3689: {{1, 1}},
	}},
	pci:  &pciVendor{classes: []uint32{pciClassOtherCommunication}, drivers: []string{"kunlun"}},
	arch: kunlunArch,

	nativeVF:        &nativeVFPolicy{runtimes: []string{RuntimeDocker}, parent: kunlunOAMParent, counts: []int{4, 2}},
	runtimes:        []string{RuntimeDocker, RuntimeNerdctl, RuntimeKube},
	hostOS:          "linux",
	hostArch:        "amd64",
	explicitDevices: true,
	// Engine sleep, PD and CPU weight offload are not offered on the P800.
	supports:            []Feature{FeatureMultiNode, FeatureKVDiskTier, FeaturePipelineParallel, FeatureDataParallel, FeatureExternalKVCache},
	collectiveInterface: true,
	crossHost:           &CrossHostTransport{Device: KunlunXDRDevice, NICsEnv: KunlunRDMANICsEnv, NeedsHostRDMA: true},
	ownCatalogImage:     true,

	cardChecks:  true,
	grantFaults: []string{HealthVendorFault, HealthMemoryUncorrectable, HealthInventoryInvalid},
	healthGuide: kunlunHealthGuide,
}

// KunlunOAMVFPCIIdentity matches the VF and PF IDs observed together on a
// 96 GiB P800 OAM. The child ID alone must not identify a whole accelerator.
func KunlunOAMVFPCIIdentity(vendor, device, parentVendor, parentDevice string) bool {
	v, _ := parseSysfsPCIID(vendor)
	d, _ := parseSysfsPCIID(device)
	pv, _ := parseSysfsPCIID(parentVendor)
	pd, _ := parseSysfsPCIID(parentDevice)
	return v == 0x1d22 && d == 0x3690 && pv == 0x1d22 && pd == 0x3688
}

func KunlunOAMPFPCIIdentity(vendor, device string) bool {
	v, _ := parseSysfsPCIID(vendor)
	d, _ := parseSysfsPCIID(device)
	return v == 0x1d22 && d == 0x3688
}

func kunlunOAMParent(vendor, name, arch string, memory int64) bool {
	return vendor == VendorKunlunxin && strings.EqualFold(name, "P800 OAM") &&
		strings.EqualFold(arch, "kl3") && memory == 96<<30
}
