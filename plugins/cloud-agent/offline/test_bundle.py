"""Integrity failures must be detected before an offline installer can mutate state."""
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch
from install import Installer, provision
from common import PLUGIN_PACKAGE, digest, extract, has_plugin_package, verify


class BundleIntegrityTest(unittest.TestCase):
    def test_builder_records_current_package_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            package = root / 'input.gwpkg'
            package.write_bytes(b'fixture')
            gpuworks = root / 'gpuworks'
            gpuworks.write_text(f"""#!{sys.executable}
from pathlib import Path
import sys

package = Path(sys.argv[4])
expected = ["plugin", "verify-file", "--file", str(package),
            "--id", "acme_hosted_agent", "--version", "0.4.1"]
if package.name == "cloud-agent.gwpkg":
    expected.append("--site")
sys.exit(sys.argv[1:] != expected)
""")
            gpuworks.chmod(0o700)
            asset_map = root / 'assets.json'
            output = root / 'bundle.tar.gz'
            inputs = {'plugin_id': 'acme_hosted_agent', 'plugin_version': '0.4.1',
                'hermes_manifest': 'fixture', 'hermes_compatibility_sha256': '0' * 64,
                'files': {PLUGIN_PACKAGE: {'path': str(package), 'sha256': digest(package)}}}
            for version, code in (('0.4.2', 2), ('0.4.1', 0)):
                asset_map.write_text(json.dumps(dict(inputs, plugin_version=version)))
                result = subprocess.run([sys.executable, str(Path(__file__).with_name('build_bundle.py')),
                    '--assets', str(asset_map), '--output', str(output), '--gpuworks', str(gpuworks)],
                    timeout=5, capture_output=True)
                self.assertEqual(result.returncode, code, result.stderr)
                self.assertEqual(output.exists(), code == 0)
            extract(output, root / 'unpack')
            bundle = root / 'unpack' / 'cloud-agent-offline'
            manifest = verify(bundle)
            self.assertTrue(has_plugin_package(manifest))
            self.assertEqual(manifest['plugin_version'], '0.4.1')

            args = SimpleNamespace(state=root / 'state', name='cloud-agent-test', ssh_port=29222,
                                   gpuworks=gpuworks, gpuworks_config=None, gpuworks_db=None)
            with patch('install.__file__', bundle / 'install.py'):
                Installer(args)
                manifest['plugin_version'] = '0.4.2'
                (bundle / 'bundle.json').write_text(json.dumps(manifest))
                with self.assertRaisesRegex(RuntimeError, 'signed Hosted Agent package verification failed'):
                    Installer(args)
            self.assertFalse(args.state.exists())

    def test_completed_runtime_is_reused_after_attach_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            unit = 'cloud-agent-test.service'
            config = {'default_agent': 'hermes'}
            (root / 'plugin-config.json').write_text(json.dumps(config))
            (root / 'install-state.json').write_text(json.dumps({'phase': 'runtime-ready', 'unit': unit}))
            worker = SimpleNamespace(root=root, unit=unit,
                                     args=SimpleNamespace(controller='http://127.0.0.1:8800', resume_stage=False))
            self.assertEqual(provision(worker), config)

    def test_changed_asset_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            asset = root / 'runtime.tar.gz'
            asset.write_bytes(b'original asset')
            (root / 'bundle.json').write_text(json.dumps({'schema': 1, 'platform': 'linux-amd64',
                'files': {'runtime.tar.gz': {'bytes': asset.stat().st_size, 'sha256': digest(asset)}}}))
            verify(root)
            asset.write_bytes(b'tampered asset')
            with self.assertRaisesRegex(RuntimeError, 'checksum mismatch'):
                verify(root)

    def test_bundle_cannot_read_outside_itself(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory) / 'bundle'
            root.mkdir()
            outside = root.parent / 'private'
            outside.write_bytes(b'not a distribution asset')
            (root / 'bundle.json').write_text(json.dumps({'schema': 1, 'platform': 'linux-amd64',
                'files': {'../private': {'bytes': outside.stat().st_size, 'sha256': digest(outside)}}}))
            with self.assertRaisesRegex(RuntimeError, 'invalid bundle member'):
                verify(root)

    def test_vendor_archive_cannot_write_outside_destination(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            archive = root / 'bad.tar'
            with tarfile.open(archive, 'w') as output:
                member = tarfile.TarInfo('../escaped')
                member.size = 1
                output.addfile(member, io.BytesIO(b'x'))
            with self.assertRaises(tarfile.FilterError):
                extract(archive, root / 'unpack')
            self.assertFalse((root / 'escaped').exists())


if __name__ == '__main__':
    unittest.main()
