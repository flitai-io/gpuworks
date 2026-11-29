# Qwen3.8-27B on P800 PCIe

Start with the single-card General profile, original BF16 weights and the public XRE r1 runner. This text profile computes in FP16.

| Web option | Requirements | Evidence |
| --- | --- | --- |
| Single-node TP8, PP1, engine DP1 | Select eight whole 96 GiB PCIe GPUs on one node and verify eight-rank all-reduce with public r1 | Hardware generation pending |
| Two nodes with one GPU each, TP2 or PP2 | Public XRE r1 and the same weight revision on both nodes | Configuration, creation and rank commands tested. Hardware generation with this image is pending |
| Two nodes with two GPUs each, TP4 or TP2×PP2 | Same as above | Same as above |

For the two-node profiles, select two nodes, one replica and engine DP1. Enter the global TP and PP degrees. Each node needs XDR and an active host RDMA compute network. Check physical GPU indexes, network interface and BKCL_RDMA_NICS for each rank. The general profile allows overrides for context, active sequences and batched tokens.
