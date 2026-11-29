"""Exercise launch command generation without starting QEMU or touching KVM."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class NetworkCommandTest(unittest.TestCase):
    def command(self, restricted, broker):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            base = root / 'base.img'
            base.touch()
            values = dict(name='cloud-agent-network-test', ssh_port=28922,
                          api_port=28930, guest_api_port=3000,
                          proxy_http_port=28980, proxy_https_port=28943,
                          memory_mib=8192, cpus=4, cube_data=False,
                          restricted_network=restricted, broker_port=broker)
            (root / 'manifest.json').write_text(json.dumps({'args': values}))
            argv = [sys.executable, str(Path(__file__).with_name('portable_vm.py')),
                    'command', '--directory', str(root), '--runtime', str(root),
                    '--base', str(base), '--ssh-public-key', str(root/'unused')]
            for key, value in values.items():
                if isinstance(value, bool):
                    if value:
                        argv.append('--'+key.replace('_', '-'))
                else:
                    argv.extend(['--'+key.replace('_', '-'), str(value)])
            return subprocess.run(argv, text=True, capture_output=True, timeout=5)

    def test_internet_enabled_preserves_local_model_broker(self):
        result = self.command(False, 28842)
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = json.loads(result.stdout)['argv']
        network = argv[argv.index('-netdev')+1]
        self.assertNotIn('restrict=on', network)
        self.assertIn('guestfwd=tcp:10.0.2.100:28842-cmd:', network)
        self.assertIn('broker_relay.py --port 28842', network)
        forwards = [part for part in network.split(',') if part.startswith('hostfwd=')]
        self.assertEqual(len(forwards), 4)
        self.assertTrue(all(part.startswith('hostfwd=tcp:127.0.0.1:') for part in forwards))

    def test_restricted_mode_keeps_broker_only(self):
        result = self.command(True, 28842)
        self.assertEqual(result.returncode, 0, result.stderr)
        argv = json.loads(result.stdout)['argv']
        network = argv[argv.index('-netdev')+1]
        self.assertIn('restrict=on', network)
        self.assertIn('guestfwd=tcp:10.0.2.100:28842-cmd:', network)

    def test_restricted_mode_requires_broker(self):
        self.assertNotEqual(self.command(True, 0).returncode, 0)

    def test_invalid_broker_is_rejected_even_with_internet(self):
        self.assertNotEqual(self.command(False, 80).returncode, 0)


if __name__ == '__main__':
    unittest.main()
