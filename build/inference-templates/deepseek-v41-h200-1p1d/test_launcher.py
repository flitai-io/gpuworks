"""Exercise the assembled H200 files, including the shared launcher code."""

from argparse import Namespace
from contextlib import contextmanager
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

import h200_tiles
import tuning

from pack_launcher import contents, optimized_contents, pack


@contextmanager
def launcher(archive=contents):
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        for name, data in archive().items():
            (root / name).write_bytes(data)
        # Test imports from the generated asset in its real layout.
        sys.path.insert(0, folder)
        try:
            import configuration
            yield configuration, root
        finally:
            sys.path.remove(folder)
            for name in ('configuration', 'common_configuration'):
                sys.modules.pop(name, None)


class LauncherTest(unittest.TestCase):
    def test_archive_is_deterministic_and_uses_the_selected_profile(self):
        files = contents()
        self.assertEqual(pack(files), pack(dict(reversed(list(files.items())))))
        self.assertNotIn('h20-1p1d.json', files)
        for name in ('common_configuration.py', 'router.py'):
            self.assertIn(b"'h200-1p1d.json'", files[name])
        profile = json.loads(files['h200-1p1d.json'])
        self.assertEqual(profile['router']['max_inflight'], 128)
        self.assertEqual(profile['router']['max_body_bytes'], 8 * 1024**2)
        for role, settings in profile['roles'].items():
            args = settings['args']
            self.assertEqual(settings['gpu_count'], 4)
            self.assertEqual(settings['env']['SGLANG_TIMEOUT_KEEP_ALIVE'], '60')
            self.assertEqual(args[args.index('--context-length') + 1], '1000000')
            self.assertEqual(args[args.index('--disaggregation-mode') + 1], role)
            self.assertEqual(args[args.index('--tp') + 1], '4')
            self.assertNotIn('--enable-hierarchical-cache', args)

    def test_unknown_image_refused_and_only_w13_repaired(self):
        with launcher() as (config, root):
            with self.assertRaisesRegex(ValueError, 'Humming'):
                config.align_w13(b'unknown')
            original = (
                b'def tune(layer_config, block_shape_n):\n'
                b'        block_shape_m = block_shape_k = 64\n'
                b'        config = {\n'
                b'            "block_shape": (block_shape_m, block_shape_n, block_shape_k),\n'
                b'        }\n'
                b'        return config["block_shape"][1]\n')
            source = root / 'humming/tune/sm90.py'
            source.parent.mkdir(parents=True)
            source.write_bytes(original)
            with patch.object(config, 'SM90_SHA256', hashlib.sha256(original).hexdigest()), \
                    patch.object(config, 'SITE', root):
                config.build_overlay(root / 'overlay')
            self.assertEqual(source.read_bytes(), original)
            # Execute a fixed test fixture to check the resulting Python branch.
            scope = {}
            exec((root / 'overlay/humming/tune/sm90.py').read_text(), scope)
            for n, k, tile, expected in [(1152, 5120, 256, 128), (1152, 5120, 128, 128),
                                         (1280, 5120, 256, 256), (1152, 4096, 256, 256)]:
                self.assertEqual(scope['tune'](Namespace(shape_n=n, shape_k=k), tile), expected)

    def test_cuda_order_tracks_assigned_uuids_and_rejects_other_devices(self):
        devices = {'prefill': ['GPU-' + str(i) for i in [3, 2, 1, 0]],
                   'decode': ['GPU-' + str(i) for i in [4, 5, 7, 6]]}
        visible = ''.join(f'GPU-{i}, 0000:0{7-i}:00.0\n' for i in range(8))
        with launcher() as (config, _):
            with patch.object(config.subprocess, 'check_output', return_value=visible):
                self.assertEqual(config.cuda_ordinals(devices), {'prefill': '4,5,6,7', 'decode': '3,2,0,1'})
            for bad in (visible.replace('GPU-7', 'GPU-9'), visible.replace('01:', '02:'),
                        visible + 'GPU-8, 0000:09:00.0\n'):
                with patch.object(config.subprocess, 'check_output', return_value=bad):
                    with self.assertRaises(ValueError):
                        config.cuda_ordinals(devices)

    def test_roles_share_overlay_but_keep_separate_runtime_paths(self):
        devices = {'prefill': ['GPU-' + str(i) for i in range(4)],
                   'decode': ['GPU-' + str(i) for i in range(4, 8)]}
        visible = ''.join(f'GPU-{i}, 0000:0{i}:00.0\n' for i in range(8))
        commands = {'prefill': {'env': {'PYTHONPATH': '/runtime:/prefill'}},
                    'decode': {'env': {'PYTHONPATH': ''}}, 'router': {'env': {}}}
        with launcher() as (config, root):
            cleanups = []
            with patch.object(config.subprocess, 'check_output', return_value=visible), \
                    patch.object(config.common_configuration, 'make_commands', return_value=(commands, devices)), \
                    patch.object(config, 'build_overlay') as build, patch.object(config.atexit, 'register', cleanups.append):
                updated, ids = config.make_commands(Namespace(cache_dir=root))
            self.assertEqual(ids, devices)
            folder = build.call_args.args[0]
            self.assertTrue(folder.is_dir())
            self.assertNotIn(root.resolve(), folder.resolve().parents,
                             "worker overlays must not survive in the engine cache")
            for role, expected in [('prefill', '0,1,2,3'), ('decode', '4,5,6,7')]:
                self.assertEqual(updated[role]['env']['CUDA_VISIBLE_DEVICES'], expected)
                self.assertEqual(updated[role]['env']['CUDA_DEVICE_ORDER'], 'PCI_BUS_ID')
                self.assertFalse(any(k.endswith('_NUM_THREADS') for k in updated[role]['env']))
            self.assertEqual(updated['prefill']['env']['PYTHONPATH'],
                             str(folder) + config.os.pathsep + '/runtime:/prefill')
            self.assertEqual(updated['decode']['env']['PYTHONPATH'], str(folder))
            self.assertEqual(updated['router']['env'], {})
            cleanups[0]()
            self.assertFalse(folder.exists())

    def test_only_proot_roles_bound_thread_pools_and_keep_overrides(self):
        commands = {
            'prefill': {'env': {'PYTHONPATH': '', 'container_execmode': 'P1', 'OMP_NUM_THREADS': '2'}},
            'decode': {'env': {'PYTHONPATH': '', 'container_execmode': 'P1'}},
            'router': {'env': {}},
        }
        with launcher() as (config, root):
            with patch.object(config.common_configuration, 'make_commands', return_value=(commands, {})), \
                    patch.object(config, 'cuda_ordinals', return_value={'prefill': '0', 'decode': '1'}), \
                    patch.object(config, 'build_overlay'), \
                    patch.object(config, 'synchronous_loader', return_value=b'fixture') as sync, \
                    patch.object(config, 'sglang_tree') as tree, \
                    patch.object(config.atexit, 'register', self.addCleanup):
                updated, _ = config.make_commands(Namespace(cache_dir=root))
            self.assertEqual([c.args[1] for c in sync.call_args_list], ['prefill', 'decode'])
            self.assertEqual([c.args[2] for c in tree.call_args_list], [{config.MODEL: b'fixture'}] * 2)
            for role in ('prefill', 'decode'):
                env = updated[role]['env']
                self.assertEqual(env['OMP_NUM_THREADS'], '2' if role == 'prefill' else '4')
                for pool in ('MKL', 'OPENBLAS', 'NUMEXPR', 'TORCH', 'RAYON'):
                    self.assertEqual(env[pool + '_NUM_THREADS'], '4')
            self.assertEqual(updated['router']['env'], {})

    def test_inline_weights_are_scoped_to_the_pinned_loader(self):
        with launcher() as (config, site):
            source = site / config.MODEL
            source.parent.mkdir(parents=True)
            raw = b'use_async_loading = should_async_load(loaded_weight)\n'
            source.write_bytes(raw)
            with patch.dict(config.MODEL_SHA256, prefill=hashlib.sha256(raw).hexdigest()):
                self.assertEqual(config.synchronous_loader(site, 'prefill'), b'use_async_loading = False\n')
                self.assertEqual(source.read_bytes(), raw)
                with self.assertRaisesRegex(ValueError, 'decode weight loader'):
                    config.synchronous_loader(site, 'decode')

    @unittest.skipUnless(sys.platform.startswith('linux'), 'the image uses Linux package symlinks')
    def test_optimized_commands_use_role_overlays_before_the_image(self):
        for mode in ('docker', 'P1'):
            with self.subTest(mode=mode), launcher(optimized_contents) as (config, root), patch.dict(sys.modules):
                sys.modules.pop('tuning', None)
                import tuning as packaged
                self.assertEqual(Path(packaged.__file__), root / 'tuning.py')
                self.check_optimized_workers(config, packaged, root, mode)

    def check_optimized_workers(self, config, packaged, root, mode):
        sites = {role: root / role for role in ('prefill', 'decode')}
        overlay = tempfile.TemporaryDirectory(dir=root)
        self.addCleanup(overlay.cleanup)
        folder = Path(overlay.name)
        if mode == 'P1':
            (folder / 'prefill').mkdir()
        sm90 = (b'class Stock:\n    def select(self):\n'
                b'        config = {\n            "block_shape": (block_shape_m, block_shape_n, block_shape_k),\n        }\n'
                b'        if gemm_type != GemmType.INDEXED:\n            return None\n')
        dense = b'def gemm():\n    if get_platform().is_sm90 and act_scale_ue8m0:\n        return stock()\n'
        loader = b'use_async_loading = should_async_load(loaded_weight)\n'
        packed = (b'def lookup():\n    if previous is None and all_indices.shape[0] != 140000:\n        return\n'
                  b'    dist.all_reduce(packet.view(torch.int32), group=parallel.tp_group.device_group)\n'
                  b'    restore(packet, output, start_token*hash_cols, QBYTES=qbytes)\n')
        helper = packaged.QUANT / 'humming_utils.py'
        fp8 = packaged.QUANT / 'fp8_utils.py'
        for role, site in sites.items():
            (site / packaged.QUANT).mkdir(parents=True)
            (site / config.MODEL).parent.mkdir()
            (site / config.MODEL).write_bytes(loader)
            (site / fp8).write_bytes(dense)
            (site / helper).write_bytes(b'compact' if role == 'prefill' else b'stock')
        (root / 'runtime').mkdir()
        (root / 'runtime/wjl_engram_packed.py').write_bytes(packed)
        humming = sites['decode'] / 'humming/tune/sm90.py'
        humming.parent.mkdir(parents=True)
        humming.write_bytes(sm90)

        def digest(data):
            return hashlib.sha256(data).hexdigest()

        commands = {role: {'env': {'PYTHONPATH': '/image/' + role, 'container_execmode': mode}} for role in sites}
        with (patch.multiple(config, SITE=sites['decode'], PREFILL=sites['prefill'], SM90_SHA256=digest(sm90),
                             MODEL_SHA256={role: digest(loader) for role in sites}),
              patch.object(config.tempfile, 'TemporaryDirectory', return_value=overlay),
              patch.object(config.atexit, 'register'),
              patch.object(config.common_configuration, 'make_commands', return_value=(commands, {})),
              patch.object(config, 'cuda_ordinals', return_value={'prefill': '0', 'decode': '1'}),
              patch.multiple(packaged, SM90_ALIGNED=digest(config.align_w13(sm90)), STOCK_FP8=digest(dense),
                             STOCK_HUMMING=digest(b'stock'), COMPACT_HUMMING=digest(b'compact'),
                             PACKED_ENGRAM=digest(packed))):
            updated, _ = config.make_commands(Namespace(cache_dir=root))
        for role, site in sites.items():
            tree = folder / role
            paths = updated[role]['env']['PYTHONPATH'].split(config.os.pathsep)
            self.assertEqual(paths, [str(tree), str(folder), '/image/' + role])
            self.assertIn('prefill=' + str(role == 'prefill'), (tree / fp8).read_text())
            self.assertEqual((tree / helper).read_bytes(), b'compact')
            self.assertEqual((tree / 'wjl_engram_packed.py').exists(), role == 'prefill')
            expected = b'use_async_loading = False\n' if mode == 'P1' else loader
            self.assertEqual((tree / config.MODEL).read_bytes(), expected)
            self.assertEqual((site / config.MODEL).read_bytes(), loader)
        self.assertIn('tune_indexed', (folder / 'humming/tune/sm90.py').read_text())
        self.assertEqual((sites['decode'] / helper).read_bytes(), b'stock')
        self.assertEqual(humming.read_bytes(), sm90)

    def test_tuned_archive_does_not_change_pd_a(self):
        base = contents()
        tuned = optimized_contents()
        self.assertEqual(base, contents())
        self.assertEqual(pack(tuned), pack(optimized_contents()))
        self.assertNotIn('tuning.py', base)
        self.assertNotIn(b'from tuning import', base['configuration.py'])
        self.assertIn(b'from tuning import install', tuned['configuration.py'])
        self.assertEqual(tuned['router.py'], base['router.py'])
        self.assertEqual(tuned['supervisor.py'], base['supervisor.py'])
        for name, data in tuned.items():
            if name.endswith('.py'):
                compile(data, name, 'exec')
        base_profile = json.loads(base['h200-1p1d.json'])
        tuned_profile = json.loads(tuned['h200-1p1d.json'])
        for worker in tuned_profile['roles'].values():
            args = worker['args']
            index = args.index('--speculative-dspark-block-size') + 1
            self.assertEqual(args[index], '4')
            args[index] = '5'
        self.assertEqual(base_profile, tuned_profile)

    def test_tile_rules_are_limited_to_known_expert_shapes(self):
        def tune(n, k, experts, rows, block):
            layer = Namespace(shape_n=n, shape_k=k, num_experts=experts)
            m = h200_tiles.block_rows(layer, rows, block[0])
            config = {'block_shape': (m, *block[1:]), 'use_stream_k': True}
            h200_tiles.tune_indexed(layer, rows, config)
            return config

        large = (176, 128, 128)
        up = tune(1152, 5120, 384, 32768, large)
        self.assertEqual(up['block_shape'], (128, 128, 128))
        self.assertEqual(up['warp_shape'], (128, 16, 128))
        self.assertFalse(up['use_stream_k'])
        for args in [(1152, 5120, 384, 32767), (1152, 5120, 128, 32768), (1280, 5120, 384, 32768)]:
            self.assertEqual(tune(*args, large), {'block_shape': large, 'use_stream_k': True})
        for block, rows, stream_k in [(8, 6, False), (16, 24, False), (32, 96, True), (176, 32768, False)]:
            down = tune(5120, 576, 384, rows, (block, 256, 64))
            self.assertIs(down['use_stream_k'], stream_k)
            self.assertNotIn('warp_shape', down)
        self.assertTrue(tune(5120, 640, 384, 6, (8, 256, 64))['use_stream_k'])

    def test_tuning_refuses_modified_sources_and_unexpected_heuristics(self):
        with self.assertRaisesRegex(ValueError, 'Unexpected'):
            tuning.checked(Path(__file__), 'f' * 64)
        with self.assertRaisesRegex(ValueError, 'anchors'):
            tuning.tune_humming('unrecognized')

    def test_fp8_dispatch_is_limited_to_verified_hopper_shapes(self):
        anchor = '    if get_platform().is_sm90 and act_scale_ue8m0:'
        for source in ('unknown', anchor + '\n' + anchor):
            with self.assertRaisesRegex(ValueError, 'Hopper activation'):
                tuning.dense_source(source)
        code = tuning.dense_source('def gemm():\n' + anchor + '\n        return stock()\n')
        compile(code, 'synthetic_fp8_utils.py', 'exec')
        self.assertIn('input_2d.dtype == torch.bfloat16', code)
        self.assertIn('elif get_platform().is_sm90 and act_scale_ue8m0:', code)
        x = Namespace(shape=(6, 5120), is_contiguous=lambda: True)
        w = Namespace(shape=(1792, 5120))
        self.assertTrue(h200_tiles.use_columns(x, w, [32, 32]))
        self.assertFalse(h200_tiles.use_columns(x, w, [128, 128]))
        self.assertFalse(h200_tiles.use_columns(x, w, (32, 32), prefill=True))
        for rows, shape, allowed in [
            (8192, (1792, 5120), True), (8191, (1792, 5120), False),
            (32768, (1152, 5120), True), (32768, (5120, 576), True), (32768, (1792, 5120), False),
        ]:
            a = Namespace(shape=(rows, shape[1]), is_contiguous=lambda: True)
            weight = Namespace(shape=shape)
            self.assertEqual(h200_tiles.use_columns(a, weight, (32, 32), prefill=True), allowed)
            self.assertFalse(h200_tiles.use_columns(a, weight, (32, 32)))
        for rows, expected in [(1, False), (384, True), (385, False)]:
            x.shape = (rows, 5120)
            self.assertEqual(h200_tiles.use_columns(x, w, (32, 32)), expected)
        x.shape = (6, 5120)
        for obj, key, val in [(w, 'shape', (256, 5120)), (x, 'shape', (6, 1024)),
                              (x, 'is_contiguous', lambda: False)]:
            with patch.object(obj, key, val):
                self.assertFalse(h200_tiles.use_columns(x, w, [32, 32]))

    @unittest.skipUnless(sys.platform.startswith('linux'), 'the image uses Linux package symlinks')
    def test_decode_tree_overrides_only_selected_sglang_modules(self):
        with tempfile.TemporaryDirectory() as d:
            site = Path(d) / 'image'
            live = Path(d) / 'decode'
            helper = tuning.QUANT / 'humming_utils.py'
            (site / tuning.QUANT).mkdir(parents=True)
            (site / helper).write_bytes(b'original')
            (site / 'humming').mkdir()
            (site / 'sglang/__init__.py').touch()
            (site / 'sglang/srt/layers/attention').mkdir()
            with launcher() as (config, _):
                (site / config.MODEL).parent.mkdir()
                (site / config.MODEL).write_bytes(b'unchanged')
                config.sglang_tree(site, live, {helper: b'compact', config.MODEL: b'sync'})
                self.assertEqual((live / config.MODEL).read_bytes(), b'sync')
                self.assertEqual((site / config.MODEL).read_bytes(), b'unchanged')
            self.assertFalse((live / 'humming').exists())
            self.assertTrue((live / 'sglang/__init__.py').is_symlink())
            self.assertTrue((live / 'sglang/srt/layers/attention').is_symlink())
            self.assertEqual((site / helper).read_bytes(), b'original')
            self.assertEqual((live / helper).read_bytes(), b'compact')

    def test_humming_hook_is_scoped_to_indexed_non_invariant_gemm(self):
        stock = (
            'class Stock:\n'
            '    def select(self, layer_config, shape_m, gemm_type, use_batch_invariant):\n'
            '        block_shape_m = 160\n'
            '        block_shape_n = 256\n'
            '        if (layer_config.shape_n, layer_config.shape_k) == (1152, 5120) and block_shape_n == 256:\n'
            '            block_shape_n = 128\n'
            '        config = {"block_shape": (block_shape_m, block_shape_n, 128)}\n'
            '        if gemm_type != GemmType.INDEXED:\n'
            '            return None\n'
            '        return config\n'
        )
        tuned = tuning.tune_humming(stock)
        compile(tuned, 'synthetic_sm90.py', 'exec')
        self.assertIn('gemm_type == GemmType.INDEXED and not use_batch_invariant', tuned)
        self.assertEqual(tuned.count('if tune_h200:'), 2)
        with self.assertRaisesRegex(ValueError, 'anchors'):
            tuning.tune_humming(stock + stock)

    def test_cp4_restores_each_ranks_values_and_exponents(self):
        try:
            import numpy as np
        except ImportError:
            self.skipTest('requires numpy for CPU packet simulation')

        class Packet(np.ndarray):
            def new_empty(self, size):
                return np.empty(size, dtype=self.dtype)

        # The packet represents the sum of disjoint contributions. Each rank must receive its own
        # quantized values followed by its own (shorter) exponent segment.
        values = np.arange(128, dtype=np.uint8).reshape(4, 32)
        scales = np.arange(160, 176, dtype=np.uint8).reshape(4, 4)
        packet = np.concatenate((values.ravel(), scales.ravel())).view(Packet)
        source = """def lookup(packet, qbytes, packet_bytes, start_token, hash_cols, output):
    if previous is None and all_indices.shape[0] != 140000:
        return None
    dist.all_reduce(packet.view(torch.int32), group=parallel.tp_group.device_group)
    return restore(packet, output, start_token*hash_cols, QBYTES=qbytes)
"""

        def scatter(dst, src, group):
            dst[:] = np.split(src, 4)[group]

        def restore(data, output, offset, QBYTES):
            self.assertEqual(offset, 0)
            return data[:QBYTES], data[QBYTES:]

        for rank in range(4):
            with self.subTest(rank=rank):
                scope = dict(torch=np, previous=None, all_indices=Namespace(shape=(32768, 24)),
                             local_tokens=8192, parallel=Namespace(tp_group=Namespace(device_group=rank)),
                             dist=Namespace(reduce_scatter_tensor=scatter), restore=restore)
                # Execute the same rewrite used by the optimized launcher.
                exec(tuning.engram_source(source), scope)
                data, exponents = scope['lookup'](packet, values.size, packet.size, rank * 8192, 24, None)
                np.testing.assert_array_equal(data, values[rank])
                np.testing.assert_array_equal(exponents, scales[rank])

    def test_fp8_zero_and_tiny_groups_match_reference_on_hopper(self):
        try:
            import torch
        except ImportError:
            self.skipTest('requires PyTorch and a Hopper GPU')
        if not torch.cuda.is_available() or torch.cuda.get_device_capability() != (9, 0):
            self.skipTest('requires a Hopper GPU')
        from h200_fp8_columns import fp8_columns

        peaks = torch.tensor([0, 1e-12, -1e-12, 1e-10, 1, -448, 450, 896],
                             device='cuda', dtype=torch.bfloat16)
        for rows in (3, 8192):
            with self.subTest(rows=rows):
                x = peaks.repeat_interleave(32).repeat(rows, 1)
                quantized, scales = fp8_columns(x)
                expected = torch.exp2(torch.ceil(torch.log2(peaks.float().abs().clamp_min(1e-10) / 448)))
                torch.testing.assert_close(scales, expected.expand(rows, -1), atol=0, rtol=0)
                reference = (peaks.float() / expected).to(torch.float8_e4m3fn).float()
                torch.testing.assert_close(quantized.float(), reference.repeat_interleave(32).expand(rows, -1),
                                           atol=0, rtol=0)

    def test_full_chunk_engram_keeps_original_offset_and_global_fallback(self):
        # Use the exact call sites, without importing PyTorch or a model.
        mock = (
            'def lookup():\r\n'
            '    def native():\r\n'
            '        return embedding._lookup(all_indices)[start_token:start_token+local_tokens]\r\n'
            '    if previous is None and all_indices.shape[0] != 140000:\r\n'
            '        return native()\r\n'
            '    slots = torch.nonzero(mask)\r\n'
            '    dist.all_reduce(packet.view(torch.int32), group=parallel.tp_group.device_group)\r\n'
            '    restore_local[(rows,)](packet, output, start_token*hash_cols, QBYTES=qbytes)\r\n'
            '    reference = native().clone()\r\n'
            '    dist.all_reduce(passed, op=dist.ReduceOp.MIN, group=parallel.tp_group.device_group)\r\n'
            '    return output if passed.item() else reference\r\n'
        )
        changed = tuning.engram_source(mock)
        compile(changed, 'engram_check.py', 'exec')
        self.assertIn('tuple(all_indices.shape) != (32768, 24) or local_tokens != 8192', changed)
        self.assertNotIn('start_token =', changed)
        self.assertIn('[start_token:start_token+local_tokens]', changed)
        self.assertIn('dist.all_reduce(passed, op=dist.ReduceOp.MIN', changed)
        self.assertIn('return output if passed.item() else reference', changed)
        self.assertEqual(changed.count('dist.reduce_scatter_tensor('), 2)
        self.assertIn('packet, output, 0, QBYTES=qbytes', changed)
        with self.assertRaisesRegex(ValueError, 'guard'):
            tuning.engram_source(mock + mock)


if __name__ == '__main__':
    unittest.main()
