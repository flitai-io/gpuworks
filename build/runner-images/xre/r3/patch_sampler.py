"""Apply the single r3 sampler change to the SHA-verified r2 source."""
from pathlib import Path

sampler = Path("vllm_kunlun/v1/sample/ops/topk_topp_sampler.py")
source = sampler.read_text()
original = "        logits = self.apply_top_k_top_p(logits, k, p)\n"
replacement = '''        if (generators and k is not None and p is not None
                and os.environ.get("GPUWORKS_XPU_VF_BYTES") in (str(24 << 30), str(48 << 30))
                and os.environ.get("GPUWORKS_XPU_VF_BDF")):
            logger.info_once("Kunlun VF: applying seeded top-k/top-p filter on CPU")
            device = logits.device
            logits = self.apply_top_k_top_p(logits.cpu(), k.cpu(), p.cpu()).to(device)
        else:
            logits = self.apply_top_k_top_p(logits, k, p)
'''
if source.count(original) != 1:
    raise SystemExit("expected exactly one native sampler filter call")
sampler.write_text(source.replace(original, replacement))
