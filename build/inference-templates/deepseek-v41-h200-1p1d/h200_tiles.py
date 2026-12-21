"""Hopper launch geometry for the 384-expert TP4 checkpoint."""


def block_rows(layer, rows, default):
    if (layer.num_experts == 384 and rows >= 32768
            and (layer.shape_n, layer.shape_k) in ((1152, 5120), (5120, 576))):
        return min(default, 128)
    return default


def tune_indexed(layer, rows, config):
    if layer.num_experts != 384:
        return
    shape = (layer.shape_n, layer.shape_k)
    block = config['block_shape']
    if rows >= 32768 and block == (128, 128, 128) and shape == (1152, 5120):
        # The expert-up matrix has nine 128-column tiles. Split the
        # N dimension within a thread block, keeping the whole K tile.
        config['warp_shape'] = (128, 16, 128)
        config['use_stream_k'] = False
    if shape == (5120, 576) and block[1:] == (256, 64):
        # For this down projection both the largest prefill and the
        # narrowest decode tiles finish faster without split reductions.
        if block[0] in (8, 16) or (rows >= 32768 and block[0] == 128):
            config['use_stream_k'] = False


# (output, input) widths observed for the 32 x 32 projection weights.
_COLUMN_WEIGHTS = frozenset({
    (5120, 8192), (32768, 1280), (1792, 5120), (1152, 5120), (5120, 576),
    (512, 5120), (4096, 1280), (1280, 5120), (25600, 6144),
})


def use_columns(activations, weight, block, prefill=False):
    rows, width = activations.shape
    shape = tuple(weight.shape)
    if (tuple(block) != (32, 32) or shape not in _COLUMN_WEIGHTS
            or width != shape[1] or not activations.is_contiguous()):
        return False
    if prefill:
        # A full CP4 chunk has 8192 rows per rank. The shared expert sees
        # the full 32768 rows after the corresponding collective.
        return rows == 8192 or (rows == 32768 and shape in ((1152, 5120), (5120, 576)))
    return 1 < rows <= 384
