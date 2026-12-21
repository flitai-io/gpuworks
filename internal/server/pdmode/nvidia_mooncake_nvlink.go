package pdmode

import "gpuworks.ai/gpuworks/internal/accelerator"

func nvidiaMooncakeNVLink() Mode {
	mode := nvidiaMooncake("sglang-nvidia-mooncake-nvlink", TransportIPC)
	mode.pickerOrder = 4
	mode.KVUsageRole = RolePrefill
	mode.Unverified = false
	mode.RuntimeFeature = accelerator.RuntimeFeatureMooncakeNVLink
	mode.SameNode, mode.NVLink = true, true
	mode.Env["SGLANG_MOONCAKE_CUSTOM_MEM_POOL"] = "INTRA_NODE_NVLINK"
	mode.Env["MC_INTRANODE_NVLINK"] = "true"
	return mode
}
