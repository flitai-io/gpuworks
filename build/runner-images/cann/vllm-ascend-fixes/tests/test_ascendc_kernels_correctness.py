#!/usr/bin/env python3
"""Pure correctness regression tests for patched AscendC QLI v8, FQLIM v1, HcPost v1 & RmsNormDynamicQuant v1 kernels.

Verifies:
1. QuantLightningIndexerV2 (arch22) against an independent PyTorch FP32 reference
   across both G=64 (rowsPerQSlot=1) and G=32 (rowsPerQSlot=2, batched L0C flush),
   modes 1/2/3, cmp_ratio=1 & 2, and duplicate/sparse candidate R11 leak fallback.
2. HcPost (HC=4 fast specialization & HC=2 generic path) against PyTorch FP32
   reference across B=1..4096, D=33..5120, aligned/unaligned D, BF16/FP16/FP32.
3. RmsNormDynamicQuant (Normal kernel fast path + beta fallback) against PyTorch
   FP32 reference across D=100..7168, B=1..4096, BF16/FP16, with/without smooth_scale & beta.
4. Upstream FusedQuantLightningIndexerManage single-card pytest suite.

Run inside a vLLM-Ascend container on an Ascend 910B NPU:
    python3 test_ascendc_kernels_correctness.py
"""
from __future__ import annotations

import argparse
import os
from pathlib import Path
import subprocess

import torch
import torch_npu  # noqa: F401
import vllm_ascend.vllm_ascend_C  # noqa: F401


def _build_batch_inputs(
    device: torch.device,
    q_lens: list[int],
    k_lens: list[int],
    *,
    g_size: int = 64,
    d_dim: int = 128,
    topk: int = 512,
    block_size: int = 128,
    cmp_ratio: int = 1,
    residuals: list[int] | None = None,
    seed: int = 42,
    cand_override: str | None = None,
    mask_mode: int = 3,
) -> dict:
    torch.manual_seed(seed)
    bsz = len(q_lens)
    total_q = sum(q_lens)
    max_q = max(q_lens)
    max_k = max(k_lens)
    blocks_per_req = [(s + block_size - 1) // block_size for s in k_lens]
    max_blocks = max(blocks_per_req)
    total_blocks = sum(blocks_per_req)

    q = torch.randint(-60, 61, (total_q, g_size, d_dim), dtype=torch.int8, device=device)
    k = torch.randint(-60, 61, (total_blocks, block_size, 1, d_dim), dtype=torch.int8, device=device)
    hot = torch.linspace(0, max(0, total_blocks - 1), min(32, total_blocks), dtype=torch.int64, device=device)
    k[hot, :4, 0, :] = torch.clamp(k[hot, :4, 0, :].int() + 40, -127, 127).to(torch.int8)

    w = (torch.rand((total_q, g_size), dtype=torch.float16, device=device) * 0.5 + 0.1).contiguous()
    qs = (torch.rand((total_q, g_size), dtype=torch.float16, device=device) * 0.05 + 0.01).contiguous()
    ks = (torch.rand((total_blocks, block_size, 1), dtype=torch.float16, device=device) * 0.05 + 0.01).contiguous()

    perm = torch.randperm(total_blocks, dtype=torch.int32, device="cpu")
    block_table = torch.zeros((bsz, max_blocks), dtype=torch.int32, device="cpu")
    off = 0
    for b, nb in enumerate(blocks_per_req):
        block_table[b, :nb] = perm[off : off + nb]
        off += nb
    block_table = block_table.to(device)

    cu_q = [0]
    for ql in q_lens:
        cu_q.append(cu_q[-1] + ql)
    cu_seqlens_q = torch.tensor(cu_q, dtype=torch.int32, device=device)
    seqused_k = torch.tensor(k_lens, dtype=torch.int32, device=device)
    cmp_res = None
    if cmp_ratio > 1:
        res_list = residuals if residuals is not None else [0] * bsz
        cmp_res = torch.tensor(res_list, dtype=torch.int32, device=device)

    meta = torch.ops._C_ascend.npu_quant_lightning_indexer_v2_metadata(
        g_size,
        1,
        d_dim,
        topk,
        2,
        cu_seqlens_q=cu_seqlens_q,
        seqused_k=seqused_k,
        cmp_residual_k=cmp_res,
        batch_size=bsz,
        max_seqlen_q=max_q,
        max_seqlen_k=max_k,
        layout_q="TND",
        layout_k="PA_BBND",
        mask_mode=mask_mode,
        cmp_ratio=cmp_ratio,
    )

    cand = torch.full((total_q, 2048), -1, dtype=torch.int32, device="cpu")
    row = 0
    for ql, kl in zip(q_lens, k_lens):
        cblks = max(1, kl // 8)
        if cand_override == "few_r11_leak":
            c_idx = torch.arange(0, min(16, cblks), dtype=torch.int32)
        elif cand_override == "dup_r11_leak":
            base = torch.arange(0, min(16, cblks), dtype=torch.int32)
            c_idx = base.repeat(2048 // base.numel() + 1)[:2048]
        elif cblks <= 2048:
            c_idx = torch.arange(0, cblks, dtype=torch.int32)
        else:
            c_idx = torch.cat(
                [
                    torch.arange(0, 512, dtype=torch.int32),
                    torch.arange(cblks // 2, cblks // 2 + 512, dtype=torch.int32),
                    torch.arange(cblks - 1024, cblks, dtype=torch.int32),
                ]
            )[:2048]
        cand[row : row + ql, : c_idx.numel()] = c_idx.unsqueeze(0)
        row += ql

    return {
        "q": q,
        "k": k,
        "w": w,
        "qs": qs,
        "ks": ks,
        "block_table": block_table,
        "cu_seqlens_q": cu_seqlens_q,
        "seqused_k": seqused_k,
        "cmp_res": cmp_res,
        "meta": meta,
        "q_lens": q_lens,
        "k_lens": k_lens,
        "residuals": residuals,
        "max_q": max_q,
        "cmp_ratio": cmp_ratio,
        "topk": topk,
        "block_size": block_size,
        "mask_mode": mask_mode,
        "cand": cand.to(device),
    }


def _pytorch_fp32_reference(inp: dict, mode: int) -> tuple[torch.Tensor, torch.Tensor | None, list]:
    """Independent PyTorch FP32 reference matching arch22 DEQF16 (2^-10), ReLU, causal & R11 leak."""
    q_cpu = inp["q"].cpu().float()
    k_cpu = inp["k"].cpu().float()
    w_cpu = inp["w"].cpu().float() * inp["qs"].cpu().float()
    ks_cpu = inp["ks"].cpu().float().squeeze(-1)
    bt = inp["block_table"].cpu()
    cand_cpu = inp["cand"].cpu() if mode == 2 else None
    topk = inp["topk"]
    cr = inp["cmp_ratio"]
    bs = inp["block_size"]

    total_q = q_cpu.shape[0]
    ref_sel = torch.full((total_q, 1, topk), -1, dtype=torch.int32)
    ref_cand = torch.full((total_q, 1, 2048), -1, dtype=torch.int32) if mode == 1 else None
    all_scores = []

    row = 0
    for b, (ql, kl) in enumerate(zip(inp["q_lens"], inp["k_lens"])):
        nb = (kl + bs - 1) // bs
        phys = bt[b, :nb].long()
        k_seq = k_cpu[phys].reshape(nb * bs, -1)[:kl]
        ks_seq = ks_cpu[phys].reshape(nb * bs)[:kl]
        res_k = inp["residuals"][b] if (cr > 1 and inp["residuals"] is not None) else 0
        act_s2_orig = kl * cr + res_k

        q_b = q_cpu[row : row + ql]
        w_b = w_cpu[row : row + ql]
        qk = torch.einsum("tgd,sd->tgs", q_b, k_seq)
        qk_relu = torch.relu(qk * (2.0**-10)).to(torch.float16).float()
        scores = torch.einsum("tg,tgs->ts", w_b, qk_relu) * ks_seq.unsqueeze(0)

        for r in range(ql):
            cu_ac = (act_s2_orig - ql + r + 1) // cr
            cu_ac = max(0, min(cu_ac, kl))
            sc = scores[r].clone()
            if cu_ac < kl:
                sc[cu_ac:] = float("-inf")
            if mode == 2 and cand_cpu is not None:
                c_row = cand_cpu[row + r]
                valid_blks = c_row[c_row >= 0].unique()
                in_cand = torch.zeros(kl, dtype=torch.bool)
                for blk in valid_blks.tolist():
                    s0 = blk * 8
                    if s0 < cu_ac:
                        in_cand[s0 : min(s0 + 8, cu_ac)] = True
                out_reach = (~in_cand) & (torch.arange(kl) < cu_ac)
                sc[out_reach] = -1e30

            all_scores.append((sc, cu_ac))
            k_take = min(topk, cu_ac)
            if k_take > 0:
                _, idxs = torch.topk(sc[:cu_ac], k_take, largest=True, sorted=True)
                ref_sel[row + r, 0, :k_take] = idxs.to(torch.int32)

            if mode == 1 and cu_ac > 0:
                nblk = (cu_ac + 7) // 8
                sc_pad = torch.full((nblk * 8,), float("-inf"), dtype=torch.float32)
                sc_pad[:cu_ac] = sc[:cu_ac]
                blk_sc = sc_pad.view(nblk, 8).max(dim=-1).values
                blk_sc[(cu_ac - 1) // 8] = float("inf")
                ck = min(2048, nblk)
                _, cidx = torch.topk(blk_sc, ck, largest=True, sorted=True)
                ref_cand[row + r, 0, :ck] = cidx.to(torch.int32)
        row += ql

    return ref_sel, ref_cand, all_scores


def _verify_scores(sel: torch.Tensor, ref_sel: torch.Tensor, all_scores: list, topk: int, tol_rel: float = 1e-3) -> int:
    mismatches = 0
    for r in range(sel.shape[0]):
        sc, cu_ac = all_scores[r]
        got_row = sel[r, 0]
        ref_row = ref_sel[r, 0]
        k_take = min(topk, cu_ac)
        if k_take < topk and not torch.all(got_row[k_take:] == -1):
            mismatches += int((got_row[k_take:] != -1).sum())
        if k_take == 0:
            continue
        got_valid = got_row[:k_take].long()
        if (got_valid < 0).any() or (got_valid >= cu_ac).any():
            mismatches += int(((got_valid < 0) | (got_valid >= cu_ac)).sum())
            continue
        if got_valid.unique().numel() != k_take:
            mismatches += k_take - got_valid.unique().numel()
            continue
        ref_valid = ref_row[:k_take].long()
        kth_score = sc[ref_valid[-1]].item()
        got_min = sc[got_valid].min().item()
        tol = max(1e-4, abs(kth_score) * tol_rel)
        if got_min < kth_score - tol:
            mismatches += int((sc[got_valid] < kth_score - tol).sum())
    return mismatches


def _verify_qli_case(
    device: torch.device,
    *,
    label: str,
    g_size: int,
    q_lens: list[int],
    k_lens: list[int],
    mode: int,
    cmp_ratio: int = 1,
    residuals: list[int] | None = None,
    cand_override: str | None = None,
    mask_mode: int = 3,
) -> None:
    inp = _build_batch_inputs(
        device,
        q_lens,
        k_lens,
        g_size=g_size,
        cmp_ratio=cmp_ratio,
        residuals=residuals,
        cand_override=cand_override,
        mask_mode=mask_mode,
    )
    out = torch.ops._C_ascend.npu_quant_lightning_indexer_v3(
        inp["q"],
        inp["k"],
        inp["w"],
        inp["qs"],
        inp["ks"],
        inp["topk"],
        2,
        block_table=inp["block_table"],
        metadata=inp["meta"],
        candidate_topk_index=inp["cand"] if mode == 2 else None,
        candidate_mode=mode,
        candidate_topk_blocks=2048,
        candidate_block_size=8,
        cu_seqlens_q=inp["cu_seqlens_q"],
        seqused_k=inp["seqused_k"],
        cmp_residual_k=inp["cmp_res"],
        max_seqlen_q=inp["max_q"],
        layout_q="TND",
        layout_k="PA_BBND",
        mask_mode=mask_mode,
        cmp_ratio=inp["cmp_ratio"],
    )
    torch.npu.synchronize()
    sel = (out[0] if isinstance(out, (tuple, list)) else out).cpu()
    ref_sel, _, all_scores = _pytorch_fp32_reference(inp, mode)
    mm = _verify_scores(sel, ref_sel, all_scores, inp["topk"])
    assert mm == 0, f"{label} (G={g_size}, mode={mode}): {mm} score mismatches vs PyTorch FP32 reference"
    print(f"[PASS] QLI v8 FP32 ref: {label} (G={g_size}, mode={mode})", flush=True)


def run_qli_correctness(device: torch.device) -> None:
    # Covers both G=64 (rowsPerQSlot=1) and G=32 (rowsPerQSlot=2, totalRows=8 batched L0C flush)
    for g_size in (64, 32):
        _verify_qli_case(device, label="mode1_c1", g_size=g_size, q_lens=[8], k_lens=[4096], mode=1)
        _verify_qli_case(
            device,
            label="mode1_c2_varlen",
            g_size=g_size,
            q_lens=[8, 5],
            k_lens=[2048, 3072],
            mode=1,
            cmp_ratio=2,
            residuals=[0, 1],
        )
        _verify_qli_case(device, label="mode2_clustered", g_size=g_size, q_lens=[8], k_lens=[20480], mode=2)
        _verify_qli_case(
            device,
            label="mode2_dup_r11_leak",
            g_size=g_size,
            q_lens=[8],
            k_lens=[4096],
            mode=2,
            cand_override="dup_r11_leak",
        )
        _verify_qli_case(device, label="mode3_dense", g_size=g_size, q_lens=[8], k_lens=[4096], mode=3)
        # Multi-gS1 per-AICore L0A-pinning regression (catches TPipe M_MTE1 EVENT_ID0..2 conflicts
        # that only trigger when each AICore executes >=2 consecutive gS1 blocks during chunked prefill).
        _verify_qli_case(device, label="multi_gs1_odd_q511_k2048", g_size=g_size, q_lens=[511], k_lens=[2048], mode=1)
        # mode=2 split-core / empty-first-tile & cross-gS1 bitmapSlot regression (catches missing
        # MTE2_MTE1 before L0A pin when blkCnt==0 on isFirstS2InnerLoop and bitmap slot aliasing).
        _verify_qli_case(device, label="mode2_ld_empty_first_q16_k32768", g_size=g_size, q_lens=[16], k_lens=[32768], mode=2)
        _verify_qli_case(device, label="mode2_multi_gs1_q259_k32768", g_size=g_size, q_lens=[259], k_lens=[32768], mode=2)
        stress_inp = _build_batch_inputs(device, [512], [2048], g_size=g_size, mask_mode=0)
        for _ in range(50):
            torch.ops._C_ascend.npu_quant_lightning_indexer_v3(
                stress_inp["q"],
                stress_inp["k"],
                stress_inp["w"],
                stress_inp["qs"],
                stress_inp["ks"],
                stress_inp["topk"],
                2,
                block_table=stress_inp["block_table"],
                metadata=stress_inp["meta"],
                candidate_topk_index=None,
                candidate_mode=1,
                candidate_topk_blocks=2048,
                candidate_block_size=8,
                cu_seqlens_q=stress_inp["cu_seqlens_q"],
                seqused_k=stress_inp["seqused_k"],
                cmp_residual_k=None,
                max_seqlen_q=stress_inp["max_q"],
                layout_q="TND",
                layout_k="PA_BBND",
                mask_mode=0,
                cmp_ratio=1,
            )
        torch.npu.synchronize()
        print(f"[PASS] QLI v8 multi-gS1 L0A pin stress: q512_k2048_mm0 x50 (G={g_size})", flush=True)


def run_hc_post_correctness(device: torch.device) -> None:
    if not hasattr(torch.ops._C_ascend, "npu_hc_post"):
        print("[SKIP] npu_hc_post op not registered in this vllm-ascend build", flush=True)
        return
    torch.manual_seed(42)
    cases = [
        (1, 4, 33, torch.bfloat16, torch.float32),
        (3, 4, 100, torch.bfloat16, torch.float32),
        (6, 4, 5120, torch.bfloat16, torch.float32),
        (65, 4, 2049, torch.bfloat16, torch.float32),
        (129, 4, 5120, torch.bfloat16, torch.float32),
        (512, 4, 5120, torch.bfloat16, torch.float32),
        (2048, 4, 5120, torch.bfloat16, torch.float32),
        (4096, 4, 5120, torch.bfloat16, torch.float32),
        (130, 4, 5120, torch.bfloat16, torch.bfloat16),
        (130, 4, 5120, torch.float16, torch.float32),
        (130, 4, 5120, torch.float16, torch.float16),
        (130, 4, 5120, torch.float32, torch.float32),
        (65, 4, 2049, torch.float32, torch.float32),       # unaligned D with (fp32, fp32)
        (4097, 4, 5120, torch.bfloat16, torch.float32),    # multi-chunk >64 tokens/core (bf16, fp32)
        (4097, 4, 5120, torch.bfloat16, torch.bfloat16),   # multi-chunk >64 tokens/core (bf16, bf16)
        (32, 2, 5120, torch.bfloat16, torch.float32),
    ]
    for bsz, hc, dim, dt1, dt2 in cases:
        x = torch.randn(1, bsz, dim, dtype=dt1, device=device)
        res = torch.randn(1, bsz, hc, dim, dtype=dt1, device=device)
        post = torch.randn(1, bsz, hc, dtype=dt2, device=device)
        comb = torch.randn(1, bsz, hc, hc, dtype=dt2, device=device)
        out = torch.ops._C_ascend.npu_hc_post(x, res, post, comb)
        torch.npu.synchronize()
        ref = (
            x.float().unsqueeze(2) * post.float().unsqueeze(-1)
            + torch.einsum("sbid,sbij->sbjd", res.float(), comb.float())
        ).to(dt1)
        max_abs = (out.float() - ref.float()).abs().max().item()
        tol = 0.08 if dt1 == torch.bfloat16 else (0.01 if dt1 == torch.float16 else 1e-4)
        assert not torch.isnan(out).any().item(), f"HcPost NaN at B={bsz}, HC={hc}, D={dim}"
        assert max_abs <= tol, f"HcPost max_abs={max_abs} > {tol} at B={bsz}, HC={hc}, D={dim}, dt=({dt1},{dt2})"
    print(f"[PASS] HcPost v1 FP32 ref ({len(cases)} cases)", flush=True)
    # Unsynced back-to-back determinism + ACL Graph replay parity check
    hx = torch.randn(1, 2049, 5120, dtype=torch.bfloat16, device=device)
    hr = torch.randn(1, 2049, 4, 5120, dtype=torch.bfloat16, device=device)
    hp = torch.randn(1, 2049, 4, dtype=torch.float32, device=device)
    hc_t = torch.randn(1, 2049, 4, 4, dtype=torch.float32, device=device)
    gold = torch.ops._C_ascend.npu_hc_post(hx, hr, hp, hc_t)
    torch.npu.synchronize()
    outs = [torch.ops._C_ascend.npu_hc_post(hx, hr, hp, hc_t) for _ in range(32)]
    torch.npu.synchronize()
    assert all(torch.equal(o, gold) for o in outs), "HcPost async back-to-back determinism mismatch"
    if hasattr(torch.npu, "NPUGraph"):
        g_x = hx.clone()
        g_r = hr.clone()
        g_p = hp.clone()
        g_c = hc_t.clone()
        torch.ops._C_ascend.npu_hc_post(g_x, g_r, g_p, g_c)
        torch.npu.synchronize()
        graph = torch.npu.NPUGraph()
        with torch.npu.graph(graph):
            g_out = torch.ops._C_ascend.npu_hc_post(g_x, g_r, g_p, g_c)
        for step in range(4):
            g_x.copy_(torch.randn_like(g_x))
            g_r.copy_(torch.randn_like(g_r))
            g_p.copy_(torch.randn_like(g_p))
            g_c.copy_(torch.randn_like(g_c))
            graph.replay()
            torch.npu.synchronize()
            eager = torch.ops._C_ascend.npu_hc_post(g_x, g_r, g_p, g_c)
            torch.npu.synchronize()
            assert torch.equal(g_out, eager), f"HcPost ACL Graph replay mismatch at step={step}"
    print("[PASS] HcPost v1 unsynced back-to-back determinism (32x) + ACL Graph replay parity", flush=True)


def run_rms_norm_dq_correctness(device: torch.device) -> None:
    if not hasattr(torch.ops._C_ascend, "npu_rms_norm_dynamic_quant"):
        print("[SKIP] npu_rms_norm_dynamic_quant op not registered in this vllm-ascend build", flush=True)
        return
    torch.manual_seed(123)
    cases = [
        # (bsz, dim, dtype, use_smooth, use_beta, signed_gamma)
        (1, 5120, torch.bfloat16, False, False, False),
        (33, 5120, torch.bfloat16, False, False, False),
        (131, 16, torch.bfloat16, True, False, False),    # D < 64 (repsFp32 == 0)
        (131, 17, torch.bfloat16, True, False, False),    # non-16-aligned D < 64
        (131, 32, torch.bfloat16, True, False, False),    # D < 64 (repsFp32 == 0)
        (131, 48, torch.bfloat16, False, False, False),   # D < 64 (repsFp32 == 0)
        (131, 64, torch.bfloat16, True, False, False),    # exact repsFp32 == 1, remsFp32 == 0
        (131, 200, torch.bfloat16, True, False, False),   # repsFp32 > 1 && remsFp32 > 0
        (131, 200, torch.bfloat16, True, False, True),    # repsFp32 > 1 && remsFp32 > 0 with signed gamma
        (128, 5120, torch.bfloat16, True, False, False),
        (128, 5120, torch.bfloat16, True, False, True),   # signed gamma on D=5120
        (512, 5120, torch.bfloat16, False, False, False),
        (2048, 5120, torch.bfloat16, True, False, False),
        (4097, 5120, torch.bfloat16, False, False, False),
        (128, 7168, torch.bfloat16, True, False, False),
        (128, 4096, torch.bfloat16, False, False, False),
        (128, 2048, torch.bfloat16, True, False, False),
        (64, 5120, torch.float16, False, False, False),
        (64, 5120, torch.float16, True, False, False),
        (64, 100, torch.bfloat16, True, False, False),
        (64, 5120, torch.bfloat16, True, True, False),
        (64, 5120, torch.bfloat16, False, True, False),
    ]
    for bsz, dim, dt, use_smooth, use_beta, signed_gamma in cases:
        x = torch.randn(bsz, dim, dtype=dt, device=device)
        gamma = torch.randn(dim, dtype=dt, device=device) if signed_gamma else (torch.randn(dim, dtype=dt, device=device).abs() + 0.5)
        smooth = (torch.randn(dim, dtype=dt, device=device).abs() + 0.5) if use_smooth else None
        beta = (torch.randn(dim, dtype=dt, device=device) * 0.2) if use_beta else None
        y_out, scale_out = torch.ops._C_ascend.npu_rms_norm_dynamic_quant(
            x, gamma, smooth_scale=smooth, beta=beta, epsilon=1e-6
        )
        torch.npu.synchronize()
        xf = x.float()
        y_ref = xf * torch.rsqrt(xf.pow(2).mean(dim=-1, keepdim=True) + 1e-6) * gamma.float()
        if beta is not None:
            y_ref = y_ref + beta.float()
        if smooth is not None:
            y_ref = y_ref * smooth.float()
        ref_scale = y_ref.abs().amax(dim=-1) / 127.0
        ref_q = torch.round(y_ref / ref_scale.unsqueeze(-1)).clamp(-127, 127).to(torch.int8)
        q_max = (y_out.int() - ref_q.int()).abs().max().item()
        sc_rel = ((scale_out - ref_scale).abs() / (ref_scale.abs() + 1e-6)).max().item()
        assert not torch.isnan(scale_out).any().item(), f"RmsNormDQ NaN at B={bsz}, D={dim}"
        assert q_max <= 1 and sc_rel < 1e-3, (
            f"RmsNormDQ fail at B={bsz}, D={dim}, dt={dt}, s={use_smooth}, b={use_beta}: q_max={q_max}, sc_rel={sc_rel}"
        )
    print(f"[PASS] RmsNormDynamicQuant v1 FP32 ref ({len(cases)} cases)", flush=True)
    rx = torch.randn(4097, 5120, dtype=torch.bfloat16, device=device)
    rg = torch.randn(5120, dtype=torch.bfloat16, device=device).abs() + 0.5
    rs = torch.randn(5120, dtype=torch.bfloat16, device=device).abs() + 0.5
    gy, gsc = torch.ops._C_ascend.npu_rms_norm_dynamic_quant(rx, rg, smooth_scale=rs, epsilon=1e-6)
    torch.npu.synchronize()
    outs = [torch.ops._C_ascend.npu_rms_norm_dynamic_quant(rx, rg, smooth_scale=rs, epsilon=1e-6) for _ in range(32)]
    torch.npu.synchronize()
    assert all(torch.equal(o[0], gy) and torch.equal(o[1], gsc) for o in outs), (
        "RmsNormDynamicQuant async back-to-back determinism mismatch"
    )
    print("[PASS] RmsNormDynamicQuant v1 unsynced back-to-back determinism (32x bit-exact)", flush=True)


def run_fqlim_upstream_pytest(vllm_ascend_root: Path) -> None:
    test_file = (
        vllm_ascend_root
        / "tests"
        / "e2e"
        / "nightly"
        / "single_node"
        / "ops"
        / "singlecard_ops"
        / "test_fused_quant_lightning_indexer_manage.py"
    )
    if not test_file.is_file():
        raise FileNotFoundError(f"Upstream FQLIM pytest file not found: {test_file}")
    subprocess.run(["pytest", "-q", str(test_file)], check=True)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="AscendC kernel correctness regression tests")
    ap.add_argument("--device", default="npu:0", help="Target NPU device (default: npu:0)")
    ap.add_argument("--vllm-ascend-root", type=Path, default=Path("/vllm-workspace/vllm-ascend"))
    ap.add_argument("--skip-fqlim-pytest", action="store_true", help="Skip upstream FQLIM pytest suite")
    ap.add_argument("--skip-qli", action="store_true", help="Skip QLI v8 FP32 reference checks")
    args = ap.parse_args(argv)

    os.environ.setdefault("PYTORCH_NPU_ALLOC_CONF", "expandable_segments:True")
    device = torch.device(args.device)
    if not args.skip_qli:
        run_qli_correctness(device)
    run_hc_post_correctness(device)
    run_rms_norm_dq_correctness(device)
    if not args.skip_fqlim_pytest:
        run_fqlim_upstream_pytest(args.vllm_ascend_root)
    print("ALL_ASCENDC_CORRECTNESS_TESTS_PASSED", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
