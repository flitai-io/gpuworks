package pdmode

func nvidiaMooncakeRDMA() Mode {
	mode := nvidiaMooncake("sglang-nvidia-mooncake-rdma", TransportMooncakeRDMA)
	// Inventory attests peer memory registration, not DMA-BUF registration.
	mode.PeerMemory = true
	return mode
}
