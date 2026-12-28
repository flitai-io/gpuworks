"""Constrain temporary Indexer storage in the pinned vLLM SM89 image.

The SM89 implementation inherits its scoring loop from the amd package.
Only the two source files on that path change, inside this container.
"""

import ast
import hashlib
import os
from pathlib import Path
import subprocess
import sys
import tempfile

MODEL = Path("/usr/local/lib/python3.12/dist-packages/vllm/models/hy_v4_flash")
OPS = "amd/indexpool_ops.py"
CALLER = "amd/compressed_indexer.py"
ADAPTER = "ampere/compressed_indexer.py"
EXPECTED = {
    OPS: "3374a774774dc4d905763fc39a0b207c63780838f68b0c4d8ab8ddbb881afba0",
    CALLER: "1dfb2212edd956491d030c9905936590a96047d3e09dc1e9aed2327d2cf2eab1",
    ADAPTER: "474b1b528c6ccecdaa9dad7b6471c96b4646c4c998f91f010d62111f166d5a79",
}

# Triton reads the source file of a decorated function. Append these functions
# to the installed module and use exactly the same definitions in the GPU test.
KERNELS = r"""
# Operations for the model's CUDA compatibility path. The caller owns
# logits and will never read the original tensor again after selection.
@triton.jit
def _hy_mask_scores(S, Upper, Width, Step, BLOCK: tl.constexpr):
    row = tl.program_id(0)
    start = tl.program_id(1) * BLOCK
    col = start + tl.arange(0, BLOCK)
    end = tl.load(Upper + row * Step)
    tl.store(S + row * Width + col, -float("inf"),
             mask=(col >= end) & (col < Width))


def _hy_scores(logits, upper):
    if (logits.ndim == 2 and upper.ndim == 1 and upper.numel() == logits.size(0)
            and logits.dtype == torch.float32 and logits.is_cuda and logits.is_contiguous()
            and not logits.requires_grad and logits.numel()):
        rows, width = logits.shape
        _hy_mask_scores[(rows, triton.cdiv(width, 1024))](
            logits, upper, width, upper.stride(0), BLOCK=1024
        )
        return logits
    columns = torch.arange(logits.shape[1], device=logits.device)
    return logits.masked_fill(columns[None] >= upper[:, None], -torch.inf)


@triton.jit
def _hy_pack_history(G, P, A, Out, SG, SP, SA, GROUPS: tl.constexpr):
    row = tl.program_id(0)
    idx = tl.arange(0, GROUPS)
    group = tl.load(G + row * SG + idx).to(tl.int32)
    p = tl.load(P + row * SP).to(tl.int32)
    live = (p >= 0) & (tl.load(A + row * SA) != 0)
    upper = tl.maximum(p, 0) // 4
    good = ((group >= 0) & (group < upper) & live).to(tl.int32)
    offset = tl.cumsum(good, 0) - 1
    count = tl.sum(good, axis=0)
    # All valid history entries precede the partial group and the padding.
    # Compact at the group level so no per-token int64 scatter is needed.
    dst = Out + row * (GROUPS * 4 + 4)
    for j in tl.static_range(0, 4):
        tl.store(dst + 4 * tl.maximum(offset, 0) + j, group * 4 + j, mask=good != 0)
        tl.store(dst + 4 * idx + j, -1, mask=idx > count)
        tail = upper * 4 + j
        tl.store(dst + 4 * count + j, tl.where(live & (tail <= p), tail, -1))
        tl.store(dst + 4 * GROUPS + j, -1, mask=count < GROUPS)


def expand_groups(group_ids, positions, ratio, active=None):
    rows = group_ids.shape[0]
    if (rows and ratio == 4 and group_ids.shape == (rows, 512) and active is not None
            and group_ids.stride(-1) == 1 and group_ids.is_cuda
            and positions.shape == active.shape == (rows,) and active.dtype == torch.bool):
        out = torch.empty((rows, 2052), dtype=torch.int32, device=group_ids.device)
        _hy_pack_history[(rows,)](group_ids, positions, active, out,
            group_ids.stride(0), positions.stride(0), active.stride(0),
            GROUPS=512, num_warps=4)
        return out
    return _hy_reference_expand(group_ids, positions, ratio, active)
"""
CHECKS = r"""
@torch.inference_mode()
def self_test():
    if not torch.cuda.is_available():
        raise RuntimeError("CUDA device not ready for Hy41 validation")
    device = "cuda"
    rng = torch.Generator(device=device).manual_seed(1048576)
    def same(a,b):
        if a.dtype != b.dtype or a.shape != b.shape or not torch.equal(a,b):
            raise RuntimeError("Hy41 candidate index mismatch")
    tested = 0
    for n, width in ((1, 64), (6, 262144), (29, 511), (105, 512),
                     (64, 1024), (64, 50048), (153, 4097), (112, 8192)):
        pos = torch.randint(0, width * 4 + 1, (n, 2), device=device, generator=rng)[:, 0]
        vals = [-1, 0, 1, 2, 3, 4, 2047, 2048, width * 4, width * 4 - 1]
        pos[:min(n,len(vals))] = torch.tensor(vals[:n], device=device)
        live = (torch.arange(n,device=device) % 7) != 5
        upper = pos // 4
        for scores in [torch.randn((n, width),device=device,generator=rng),
                       torch.zeros((n,width),device=device)]:
            scores[:, 1::29] = -torch.inf
            keep = scores.clone()
            original = old_select(keep, upper, 512)
            actual = select_groups(scores, upper, 512)
            same(actual, original)
            same(scores, keep.masked_fill(torch.arange(width,device=device)[None] >= upper[:, None], -torch.inf))
            base = _hy_reference_expand(original, pos, 4, live)
            same(expand_groups(actual, pos, 4, live), base)
            mix = torch.randint(-2,width+1,(n,512),dtype=torch.int32,device=device,generator=rng)
            same(expand_groups(mix,pos,4,live), _hy_reference_expand(mix,pos,4,live))
            same(expand_groups(mix,pos,2,None), _hy_reference_expand(mix,pos,2,None))
            tested += 1
    torch.cuda.synchronize()
    print(f"Hy41 tensor tests passed {tested} cases: logits, indices, packed output", flush=True)

if __name__ == "__main__":
    self_test()
"""
MASK = (
    "    columns = torch.arange(logits.shape[1], device=logits.device)\n"
    "    scores = logits.masked_fill(columns[None] >= upper[:, None], -torch.inf)"
)
OPTIMIZED_MASK = "    scores = _hy_scores(logits, upper)"
EXPAND = "def expand_groups("
REFERENCE_EXPAND = "def _hy_reference_expand("
SELECT = "            recalled = select_groups(logits, bounds, self.group_budget)\n"
RELEASE = SELECT + "            del logits  # discard before allocating the next score chunk\n"


def replace_once(text, old, new):
    if text.count(old) != 1:
        raise RuntimeError(f"Unexpected Indexer source near {old[:46]!r}")
    return text.replace(old, new)


def original(path, name):
    if path.is_symlink() or not path.is_file():
        raise RuntimeError(f"Missing or symlinked source: {name}")
    text = path.read_bytes().decode("utf-8")
    # Check each file independently. A restart between the two atomic writes
    # must recover without double-patching or accepting arbitrary local edits.
    if name == OPS and text.endswith(KERNELS):
        text = replace_once(text.removesuffix(KERNELS), REFERENCE_EXPAND, EXPAND)
        text = replace_once(text, OPTIMIZED_MASK, MASK)
    if name == CALLER and RELEASE in text:
        text = replace_once(text, RELEASE, SELECT)
    if hashlib.sha256(text.encode()).hexdigest() != EXPECTED[name]:
        raise RuntimeError(f"Source mismatch for {name} in the Hy4.1 SM89 image")
    return text


def function(source, name):
    matches = [node for node in ast.parse(source).body
               if isinstance(node, ast.FunctionDef) and node.name == name]
    if len(matches) != 1:
        raise RuntimeError(f"Expected one definition of {name}")
    return ast.get_source_segment(source, matches[0]) + "\n\n"


def verify_gpu(before, after):
    # Exercise the image's actual reference functions before replacing either file.
    program = (
        "import torch\nimport torch.nn.functional as F\n"
        "import triton\nimport triton.language as tl\n\n"
        + replace_once(function(before, "select_groups"), "def select_groups(", "def old_select(")
        + function(after, "_hy_reference_expand") + KERNELS + "\n"
        + function(after, "select_groups") + CHECKS
    )
    with tempfile.TemporaryDirectory(prefix="hy41-score-") as folder:
        path = Path(folder) / "test_indexer.py"
        path.write_text(program, encoding="utf-8")
        subprocess.run([sys.executable, str(path)], check=True, timeout=600)


def install(path, source):
    body = source.encode("utf-8")
    if path.read_bytes() == body:
        return
    with tempfile.TemporaryDirectory(dir=path.parent, prefix=".hy41-") as folder:
        temp = Path(folder) / path.name
        temp.write_bytes(body)
        temp.chmod(0o644)
        os.replace(temp, path)


def apply(root):
    original(root / ADAPTER, ADAPTER)
    ops = original(root / OPS, OPS)
    caller = original(root / CALLER, CALLER)
    updated = replace_once(ops, EXPAND, REFERENCE_EXPAND)
    updated = replace_once(updated, MASK, OPTIMIZED_MASK) + KERNELS
    updated_caller = replace_once(caller, SELECT, RELEASE)
    compile(updated, str(root / OPS), "exec")
    compile(updated_caller, str(root / CALLER), "exec")
    verify_gpu(ops, updated)
    install(root / OPS, updated)
    install(root / CALLER, updated_caller)


if __name__ == "__main__":
    apply(MODEL)
    print("Hy41 Indexer temporary-buffer reuse enabled", flush=True)
