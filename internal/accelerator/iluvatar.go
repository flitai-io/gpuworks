package accelerator

// iluvatarRuntimeDevice is the control node the Corex runtime opens before it
// allocates device memory; without it every card fails with error 1001.
const iluvatarRuntimeDevice = "/dev/itrctl"

// IluvatarSDKDir is where Corex installs its user space, CLI and runtime
// libraries included. An SSH login or a service often has it on neither PATH
// nor LD_LIBRARY_PATH, so callers fall back to this tree.
const IluvatarSDKDir = "/usr/local/corex"

// IluvatarSDKBinDir is the Corex SDK's CLI directory on the host.
const IluvatarSDKBinDir = IluvatarSDKDir + "/bin"

// IluvatarPrecheckCommand lists the cards with ixsmi from PATH or the Corex
// SDK. It prints nothing and fails when neither holds an ixsmi that lists
// cards, so the precheck reports the host as lacking a GPU CLI.
const IluvatarPrecheckCommand = `smi="$(command -v ixsmi 2>/dev/null)"
if [ -z "$smi" ]; then smi=` + IluvatarSDKBinDir + `/ixsmi; fi
[ -x "$smi" ] && cards="$("$smi" -L 2>/dev/null)" && [ -n "$cards" ] && printf '%s\n' "$cards"`

// iluvatarVendor is Iluvatar Corex (天数智芯). PCI identity measured
// 2026-12-07 on ilu-mr-v100-host: MR-V100 1e3e:0002 class 0x1200 bound to iluvatar
// (16 cards, ixsmi 5.0.0). Workloads run on docker with explicitly selected
// cards; the image's Corex user space needs the host's libcuda and libixml,
// which the injection mounts.
var iluvatarVendor = vendorSpec{
	id:           VendorIluvatar,
	brand:        "Iluvatar",
	frameworks:   []string{"corex"},
	named:        contains("iluvatar", "corex"),
	precedence:   80,
	namePrefixes: []string{"iluvatar"},
	domestic:     true,

	tool:           "ixsmi",
	detectCommand:  "ixsmi",
	controlDevices: []string{iluvatarRuntimeDevice},
	pciID:          0x1e3e,
	pci: &pciVendor{
		baseClasses: []uint32{pciBaseClassAccelerators},
		drivers:     []string{"iluvatar"},
	},
	pciModels: []PCIModel{
		{Device: 0x0002, Name: "MR-V100", Provenance: "ixsmi on ilu-mr-v100-host, 2026-12-07: all sixteen cards it serves"},
	},

	runtimes:        []string{RuntimeDocker},
	hostOS:          "linux",
	hostArch:        "amd64",
	explicitDevices: true,
	ownCatalogImage: true,
}
