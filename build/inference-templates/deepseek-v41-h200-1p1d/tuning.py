"""Install the optimized template's private H200 overrides."""

import hashlib
import os
from pathlib import Path
import shutil

SITE = Path('/opt/sglang/lib/python3.12/site-packages')
PREFILL = Path('/opt/gpuworks/deepseek-v41-pd/prefill')
QUANT = Path('sglang/srt/layers/quantization')
SM90_ALIGNED = 'e514ec08a9ef86f23a8b4beb59b040318e67d151166251e97fbf596cd2c89d69'
STOCK_HUMMING = '73750cbdb0bd7ec2babce25552c957bc159df870411fe9126cb7300de9fb3036'
COMPACT_HUMMING = '896274f312734224c55496abf881bf7ee6f2b8e65a6ca4b1ffcf31b1542314bc'
PACKED_ENGRAM = '4411511861a3d711b7354830b0c311b2055605a09a46caa776396ab055dda18e'
STOCK_FP8 = '31ee485f151f504d70a7c7e7e99d067d8fc412c9c3434ce0336545927b0585e6'


def checked(path, digest):
    data = path.read_bytes()
    if hashlib.sha256(data).hexdigest() != digest:
        raise ValueError(f'Unexpected {path.name}. Use the pinned H200 runner and matching launcher.')
    return data


def tune_humming(source):
    # Insert two calls in the shape-checked heuristic created by configuration.py.
    up = '        if (layer_config.shape_n, layer_config.shape_k) == (1152, 5120) and block_shape_n == 256:'
    finalize = '        if gemm_type != GemmType.INDEXED:'
    before, marker, after = source.partition(up)
    if not marker or up in after or finalize not in after:
        raise ValueError('Missing Humming tuning anchors')
    choose_rows = (
        '        tune_h200 = gemm_type == GemmType.INDEXED and not use_batch_invariant\n'
        '        if tune_h200:\n'
        '            from h200_tiles import block_rows, tune_indexed\n'
        '            block_shape_m = block_rows(layer_config, shape_m, block_shape_m)\n'
    )
    choose_warps = (
        '        if tune_h200:\n'
        '            tune_indexed(layer_config, shape_m, config)\n'
    )
    return before + choose_rows + marker + after.replace(finalize, choose_warps + finalize, 1)


def sglang_tree(site, directory, overrides):
    """Mirror just the SGLang package, keeping all unrelated packages on their original path."""
    source = site
    for component in QUANT.parts:
        source = source / component
        dest = directory / source.relative_to(site)
        dest.mkdir(parents=True)
        for child in source.iterdir():
            rel = child.relative_to(site)
            if child.name == '__pycache__' or rel in QUANT.parents or rel == QUANT:
                continue
            # @@ Import unchanged sibling modules from the pinned image.
            if rel not in overrides:
                (dest / child.name).symlink_to(child, target_is_directory=child.is_dir())
    for relative, data in overrides.items():
        (directory / relative).write_bytes(data)


def dense_source(source, prefill=False):
    anchor = '    if get_platform().is_sm90 and act_scale_ue8m0:'
    if source.count(anchor) != 1:
        raise ValueError('Missing the Hopper activation quantizer')
    return source.replace(anchor, f'''    from h200_tiles import use_columns
    if (get_platform().is_sm90 and act_scale_ue8m0 and input_2d.dtype == torch.bfloat16
            and use_columns(input_2d, weight, block_size, prefill={prefill})):
        from h200_fp8_columns import fp8_columns
        q_input, x_scale = fp8_columns(input_2d)
    elif get_platform().is_sm90 and act_scale_ue8m0:''')


def engram_source(source):
    """Enable the runner's bitwise-checked Engram lookup on a full CP4 chunk."""
    source = source.replace('\r\n', '\n')
    guard = 'if previous is None and all_indices.shape[0] != 140000:'
    if source.count(guard) != 1:
        raise ValueError('Engram activation guard changed')
    source = source.replace(guard, 'if tuple(all_indices.shape) != (32768, 24) or local_tokens != 8192:')
    source = source.replace('actual140K', 'full CP4 chunk')
    collective = '    dist.all_reduce(packet.view(torch.int32), group=parallel.tp_group.device_group)\n'
    if source.count(collective) != 1:
        raise ValueError('Engram packet collective changed')
    slot = 'packet, output, start_token*hash_cols,'
    if source.count(slot) != 1:
        raise ValueError('Engram restore offset changed')
    source = source.replace(slot, 'packet, output, 0,')
    source = source.replace(collective, """    # CP4: the first segment contains FP8 bytes, the second their exponents.
    # The indices were gathered in CP rank order and a row has only one
    # owner. Reduce the two segments separately to preserve their alignment.
    group = parallel.tp_group.device_group
    local_qbytes = qbytes // 4
    local = packet.new_empty(packet_bytes // 4)
    dist.reduce_scatter_tensor(local[:local_qbytes].view(torch.int32),
                               packet[:qbytes].view(torch.int32), group=group)
    dist.reduce_scatter_tensor(local[local_qbytes:].view(torch.int32),
                               packet[qbytes:].view(torch.int32), group=group)
    packet, qbytes = local, local_qbytes
""")
    return source

def install(directory, commands):
    sm90 = directory / 'humming/tune/sm90.py'
    code = tune_humming(checked(sm90, SM90_ALIGNED).decode())
    compile(code, str(sm90), 'exec')
    shutil.copyfile(Path(__file__).with_name('h200_tiles.py'), directory / 'h200_tiles.py')
    sm90.write_text(code, encoding='utf-8')

    # The image already contains the compact FP4 helper for prefill. Decode
    # uses the same TP4 dimensions, so it can use this file in isolation.
    helper = QUANT / 'humming_utils.py'
    checked(SITE / helper, STOCK_HUMMING)
    compact = checked(PREFILL / helper, COMPACT_HUMMING)
    dense = QUANT / 'fp8_utils.py'
    shutil.copyfile(Path(__file__).with_name('h200_fp8_columns.py'), directory / 'h200_fp8_columns.py')
    for role, site in [('prefill', PREFILL), ('decode', SITE)]:
        # Preserve the runner's separate CP and DP packages, including attention.
        body = dense_source(checked(site / dense, STOCK_FP8).decode(), prefill=role == 'prefill')
        compile(body, str(dense), 'exec')
        files = {dense: body.encode()}
        if role == 'decode':
            files[helper] = compact
        target = directory / role
        sglang_tree(site, target, files)
        if role == 'prefill':
            packed = 'wjl_engram_packed.py'
            raw = checked(PREFILL.parent / 'runtime' / packed, PACKED_ENGRAM)
            code = engram_source(raw.decode())
            compile(code, packed, 'exec')
            (target / packed).write_text(code, encoding='utf-8')
        env = commands[role]['env']
        env['PYTHONPATH'] = os.pathsep.join((str(target), env['PYTHONPATH']))
