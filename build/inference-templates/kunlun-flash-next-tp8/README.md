# Qwen3.8-Flash-Next on P800 OAM

This recipe produces an optional schema 4 inference catalog for the BF16
Flash-Next checkpoint. The profile uses FP16 compute with global TP8, PP1
and engine DP1. Use Docker with eight 96 GiB P800 OAM cards on one host
or four on each of two hosts. The two-host layout requires XDR and host RDMA.

From the source root, bind a qualified Qwen4Exp runner by manifest digest
and import the resulting archive under **Inference templates → Import**.

```sh
read -r FLASH_NEXT_IMAGE
python3 build/inference-templates/kunlun-flash-next-tp8/build.py \
  --image "$FLASH_NEXT_IMAGE" --output flash-oam.tgz
```

The supplied parameters come from a site recipe on XRE 5.0.21.46 and
vLLM 0.25.1. Qualify the image and topology on the target whole-card hosts
before using the profile.
