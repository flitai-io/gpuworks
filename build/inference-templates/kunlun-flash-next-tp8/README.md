# Qwen3.8-Flash-Next on P800 OAM

This recipe produces an optional schema 3 inference catalog for the BF16
Flash-Next checkpoint. The profile uses BF16 compute (`--dtype bfloat16`),
`PIECEWISE` XPU graph capture sizes `[1, 2, 4, 8, 16, 32, 64]` with the
`qwen4_exp` splitting ops, MTP3 speculative decoding, and global TP8, PP1,
and engine DP1. Use Docker with eight 96 GiB P800 OAM cards on one host
or four on each of two hosts. The two-host layout requires XDR and host RDMA.

From the source root, bind a qualified Qwen4Exp runner by manifest digest
and import the resulting archive under **Inference templates → Import**.

```sh
read -r FLASH_NEXT_IMAGE
python3 build/inference-templates/kunlun-flash-next-tp8/build.py \
  --image "$FLASH_NEXT_IMAGE" --output flash-oam.tgz
```

The supplied parameters come from a custom XRE 5.0.21.46 / vLLM 0.25.1
site recipe. Qualify the exact image and topology on the target whole-card
hosts before importing the profile. With public r2, MTP and prefix caching
hit a missing SHORT_CONV copy function on the first chat request. To use
public r2, select the preinstalled single-node BF16 piecewise profile in
the [OAM field catalog](../kunlun-oam-flash-256k/README.md).
