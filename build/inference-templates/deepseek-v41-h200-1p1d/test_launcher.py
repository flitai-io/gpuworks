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

from pack_launcher import contents, pack


@contextmanager
def launcher():
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        for name, data in contents().items():
            (root / name).write_bytes(data)
        # @@ Test imports from the generated asset in its real layout.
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
            # @@ Execute a fixed test fixture to check the resulting Python branch.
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
            for role, expected in [('prefill', '0,1,2,3'), ('decode', '4,5,6,7')]:
                self.assertEqual(updated[role]['env']['CUDA_VISIBLE_DEVICES'], expected)
                self.assertEqual(updated[role]['env']['CUDA_DEVICE_ORDER'], 'PCI_BUS_ID')
            self.assertEqual(updated['prefill']['env']['PYTHONPATH'],
                             str(folder) + config.os.pathsep + '/runtime:/prefill')
            self.assertEqual(updated['decode']['env']['PYTHONPATH'], str(folder))
            self.assertEqual(updated['router']['env'], {})
            cleanups[0]()
            self.assertFalse(folder.exists())


if __name__ == '__main__':
    unittest.main()
