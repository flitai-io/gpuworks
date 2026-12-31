"""BW1000 TP8 GLM-5.4. Stripe each 64-token KV page across HSW peers."""

import torch
import triton
import triton.language as tl
from sglang.srt.mem_cache.glm54_hsw_layout import (
    hot_rows,
    hot_tag_slice,
    move_source,
    stripe_owner,
)

_owner = triton.jit(stripe_owner)
_source = triton.jit(move_source)


@triton.jit
def _load_slots(
    ptrs,
    lid,
    mask,
    slots,
    dst,
    positions,
    valid,
    tags=None,
    hot_data=None,
    HOT: tl.constexpr = 0,
):
    # XOR permutes the layers in a group; the last group has only two layers.
    # Only offsets inside the page matter, so whole-page HiCache copies preserve it.
    owner = _owner(lid, slots, mask)
    address = tl.load(ptrs + owner).to(tl.pointer_type(tl.bfloat16))
    base = address + slots * 576
    if HOT > 0:
        # A new prefill block is already present on every rank. Reuse the
        # tagged local row, even when a different rank owns the persistent copy.
        key = tl.maximum(slots, 0) % HOT
        cached = (slots > 0) & (tl.load(tags + key) == slots)
        local_i64 = (hot_data + key * 576).to(tl.int64)
        base = tl.where(cached, local_i64, base.to(tl.int64)).to(
            tl.pointer_type(tl.bfloat16)
        )
    at = base[:, None]
    to = dst + positions[:, None] * 576
    h = tl.arange(0, 512)[None, :]
    r = 512 + tl.arange(0, 64)[None, :]
    tl.store(
        to + h, tl.load(at + h, mask=valid[:, None], other=0.0), mask=valid[:, None]
    )
    tl.store(
        to + r, tl.load(at + r, mask=valid[:, None], other=0.0), mask=valid[:, None]
    )


@triton.jit
def _stage_visible(
    ptrs,
    lid,
    mask,
    dst,
    req_table,
    req_ids,
    lengths,
    stride,
    tags,
    hot_data,
    HOT: tl.constexpr,
    CAP: tl.constexpr,
    ROWS: tl.constexpr,
):
    req = tl.program_id(1)
    start = tl.program_id(0) * ROWS
    seq_len = tl.load(lengths + req)
    if start >= seq_len:
        return
    which = tl.load(req_ids + req)
    pos = start + tl.arange(0, ROWS)
    slot = tl.load(req_table + which * stride + pos, mask=pos < seq_len, other=0).to(
        tl.int32
    )
    valid = (pos < seq_len) & (slot >= 0) & (slot < CAP)
    _load_slots(ptrs, lid, mask, slot, dst, slot, valid, tags, hot_data, HOT)


@triton.jit
def _write_stripe(
    loc,
    claims,
    tags,
    k,
    rope,
    shadow,
    dst,
    kstride,
    rstride,
    select,
    MASK: tl.constexpr,
    HOT: tl.constexpr,
    CAP: tl.constexpr,
):
    row = tl.program_id(0)
    slot = tl.load(loc + row).to(tl.int32)
    if slot <= 0 or slot >= CAP:
        return
    j = slot % HOT
    local = ((slot >> 3) & MASK) == select
    hit = tl.load(claims + j) == slot
    if not (local or hit):
        return
    d = tl.arange(0, 512)
    r = tl.arange(0, 64)
    value = tl.load(k + row * kstride + d)
    angle = tl.load(rope + row * rstride + r)
    if local:
        tl.store(dst + slot * 576 + d, value)
        tl.store(dst + slot * 576 + 512 + r, angle)
    if hit:
        tl.store(tags + j, slot)
        tl.store(shadow + j * 576 + d, value)
        tl.store(shadow + j * 576 + 512 + r, angle)


@triton.jit
def _fill_grouped(
    flags,
    ptrs,
    lid,
    mask,
    dst,
    rank,
    CAP: tl.constexpr,
):
    # Scan one 64-slot page per workgroup. Rotate the eight 8-row runs by
    # rank and page so the whole TP team does not read the same HSW peer
    # first. This only permutes visits, never the KV owner or destination.
    page = tl.program_id(0)
    start = page * 64
    tile = start + tl.arange(0, 64)
    present = tl.load(flags + tile, mask=tile < CAP, other=0).to(tl.int32)
    if tl.sum(present, axis=0) == 0:
        return
    rotation = 8 * ((page ^ rank) & 7)
    for i in tl.range(0, 64, 8, loop_unroll_factor=1):
        slot = start + (i ^ rotation) + tl.arange(0, 8)
        need = tl.load(flags + slot, mask=slot < CAP, other=0).to(tl.int32)
        if tl.sum(need, axis=0) != 0:
            _load_slots(ptrs, lid, mask, slot, dst, slot, need != 0)


@triton.jit
def _copy_snapshot(
    ptrs, rank, src, target, checked, temporary, N: tl.constexpr, CAP: tl.constexpr
):
    # For an accepted-token move the two offsets may select different peers.
    g = tl.program_id(1)
    i = tl.program_id(0)
    old = tl.load(src + i)
    new = tl.load(target + i)
    # Verify the scheduler's slot pair before narrowing indices and accessing
    # raw IPC pointers. A padded pair may only read and write sentinel row 0.
    valid = (old > 0) & (old < CAP) & (new > 0) & (new < CAP)
    old = tl.where(valid, old, 0).to(tl.int32)
    new = tl.where(valid, new, 0).to(tl.int32)
    if g == 0:
        tl.store(checked + i, new)
    low = tl.where(g == 13, 1, 7)
    owner = _source(g * 8 + rank, old, new, low)
    p = tl.load(ptrs + owner).to(tl.pointer_type(tl.bfloat16)) + old * 576
    q = temporary + (g * N + i) * 576
    a = tl.arange(0, 512)
    b = 512 + tl.arange(0, 64)
    tl.store(q + a, tl.load(p + a))
    tl.store(q + b, tl.load(p + b))


@triton.jit
def _claim(loc, claims, count, CAP: tl.constexpr, HOT: tl.constexpr, BS: tl.constexpr):
    p = tl.program_id(0) * BS + tl.arange(0, BS)
    slot = tl.load(loc + p, mask=p < count, other=0).to(tl.int32)
    # Claims apply to this write only. Colliding rows keep their authoritative
    # peer copy. Publish one deterministic tag and its data in the next kernel.
    tl.atomic_max(
        claims + (slot % HOT), slot, mask=(slot > 0) & (slot < CAP), sem="relaxed"
    )


@triton.jit
def _translate(
    idx,
    out,
    tags,
    flags,
    count,
    active,
    scratch,
    CAP: tl.constexpr,
    HOT: tl.constexpr,
    BLOCK: tl.constexpr,
):
    p = tl.program_id(0) * BLOCK + tl.arange(0, BLOCK)
    slot = tl.load(idx + p, mask=p < count, other=-1).to(tl.int32)
    key = tl.maximum(slot, 0) % HOT
    valid = (slot >= 0) & (slot < CAP)
    hit = valid & (slot > 0) & (tl.load(tags + key) == slot)
    # Repeated indexer selections and MTP rows share one physical copy.
    tl.store(flags + slot, 1, mask=valid & (~hit))
    remap = tl.where(hit, active + key, tl.where(valid, scratch + slot, -1))
    tl.store(out + p, remap, mask=p < count)


class StripeKV:
    def __init__(self, pool, peers):
        self.peers = peers
        self.hot = hot_rows()
        self.rows = pool.size + pool.page_size
        self.a = self.hot * pool.layer_num
        self.b = self.a + self.rows
        total = self.b + self.rows
        if (
            total * 1152 >= 2**31
            or pool.dtype != torch.bfloat16
            or pool.page_size != 64
            or pool.layer_num != 106
        ):
            raise ValueError("Unsupported GLM BF16 page layout")
        self.data = torch.zeros((total, 1, 576), dtype=pool.dtype, device=pool.device)
        self.ptrs = torch.tensor(
            [x.data_ptr() for x in peers.buffers], dtype=torch.int64, device=pool.device
        )
        self.tags = torch.full(
            (pool.layer_num, self.hot), -1, dtype=torch.int32, device=pool.device
        )
        self.claims = torch.empty((self.hot,), dtype=torch.int32, device=pool.device)
        self.flags = torch.empty((self.rows,), dtype=torch.uint8, device=pool.device)

    def resident_bytes(self):
        # Remote IPC views count towards the logical shape, not this card's HBM.
        return sum(
            t.nbytes
            for t in (
                self.peers.blocks[self.peers.rank],
                self.data,
                self.ptrs,
                self.tags,
                self.flags,
                self.claims,
            )
        )

    def reset(self, layer_id=None):
        if layer_id is None:
            self.tags.fill_(-1)
        else:
            self.tags[hot_tag_slice(layer_id)].fill_(-1)

    def store(self, pool, lid, loc, k, r):
        if not loc.numel():
            return
        if r is None and k.shape[-1] == 576:
            k, r = k[..., :512], k[..., 512:]
        if (
            r is None
            or k.shape[-1] != 512
            or r.shape[-1] != 64
            or k.stride(-1) != 1
            or r.stride(-1) != 1
            or k.shape[0] != loc.numel()
            or r.shape[0] != loc.numel()
        ):
            raise ValueError("Unsupported MLA write geometry")
        if pool.layer_transfer_counter is not None:
            pool.layer_transfer_counter.wait_until(min((lid // 8) * 8 + 7, 105))
        loc = loc.contiguous()
        rank = self.peers.rank
        dst = self.peers.buffers[min(lid // 8 * 8 + rank, 105)]
        self.claims.zero_()
        _claim[(triton.cdiv(loc.numel(), 256),)](
            loc, self.claims, loc.numel(), self.rows, self.hot, 256
        )
        _write_stripe[(loc.numel(),)](
            loc,
            self.claims,
            self.tags[lid],
            k,
            r,
            self.data[lid * self.hot :],
            dst,
            k.stride(0),
            r.stride(0),
            (lid % 8) ^ rank,
            7 if lid < 104 else 1,
            self.hot,
            self.rows,
            num_warps=2,
        )
        self.peers.publish()

    def move(self, target, src):
        n = target.numel()
        if src.numel() != n:
            raise ValueError("Each accepted token requires a source and target slot")
        if not n:
            return
        self.reset()
        checked = torch.empty((n,), device=target.device, dtype=torch.int64)
        layers = self.peers.buffers[self.peers.rank :: 8]
        tmp = torch.empty(
            (len(layers), n, 1, 576), dtype=self.data.dtype, device=self.data.device
        )
        _copy_snapshot[(n, len(layers))](
            self.ptrs,
            self.peers.rank,
            src.contiguous(),
            target.contiguous(),
            checked,
            tmp,
            n,
            self.rows,
            num_warps=2,
        )
        self.peers.publish()
        for i, buffer in enumerate(layers):
            buffer[checked] = tmp[i]
        self.peers.publish()

    def read(self, lid, kv, page, backend, batch, secondary=False):
        if page is None:
            raise RuntimeError("Expected a physical DSA slot table")
        scratch = self.b if secondary else self.a
        full = self.data[scratch : scratch + self.rows]
        mask = 7 if lid < 104 else 1
        # The auxiliary loop bank is a 128-slot sliding window. Even during
        # prefill the exact selected slots cost much less than the whole history.
        if (
            not secondary
            and page.shape[0] > 128
            and not batch.forward_mode.is_target_verify()
            and not batch.forward_mode.is_draft_extend_v2()
        ):
            seq = batch.seq_lens_cpu
            table = backend.req_to_token
            ids = batch.req_pool_indices
            if (
                not isinstance(seq, torch.Tensor)
                or seq.device.type != "cpu"
                or ids.ndim != 1
                or table.stride(1) != 1
            ):
                raise RuntimeError("Unexpected GLM prefill metadata")
            size = int(seq.max().item())
            if size:
                _stage_visible[(triton.cdiv(size, 8), ids.numel())](
                    self.ptrs,
                    lid,
                    mask,
                    full,
                    table,
                    ids,
                    batch.seq_lens,
                    table.stride(0),
                    self.tags[lid],
                    self.data[lid * self.hot :],
                    self.hot,
                    self.rows,
                    8,
                    num_warps=4,
                )
            return full, page
        if not page.numel():
            return full, page
        idx = page.contiguous()
        out = torch.empty_like(idx)
        self.flags.zero_()
        _translate[(triton.cdiv(idx.numel(), 256),)](
            idx,
            out,
            self.tags[lid],
            self.flags,
            idx.numel(),
            lid * self.hot,
            scratch,
            self.rows,
            self.hot,
            256,
            num_warps=4,
        )
        _fill_grouped[(triton.cdiv(self.rows, 64),)](
            self.flags,
            self.ptrs,
            lid,
            mask,
            full,
            self.peers.rank,
            self.rows,
            num_warps=8,
        )
        return self.data, out
