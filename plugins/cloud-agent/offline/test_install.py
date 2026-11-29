"""Cold SSH probes may time out; identity mismatches must still fail closed."""
import subprocess
import unittest
from unittest.mock import patch
from install import Installer


class GuestReadinessTest(unittest.TestCase):
    def worker(self):
        worker = Installer.__new__(Installer)
        worker.ssh = ['ssh', '-o', 'StrictHostKeyChecking=yes', 'owned-guest']
        worker.identity = 'expected-vm'
        return worker

    def test_cold_login_timeout_is_retried_without_recreating_vm(self):
        responses = [subprocess.TimeoutExpired('ssh', 15),
                     subprocess.CompletedProcess('ssh', 0, stdout='expected-vm\n')]
        with patch('install.subprocess.run', side_effect=responses) as run, patch('install.time.sleep'):
            self.worker().wait_ssh()
        self.assertEqual(run.call_count, 2)

    def test_wrong_vm_identity_is_rejected(self):
        result = subprocess.CompletedProcess('ssh', 0, stdout='unrelated-vm\n')
        with patch('install.subprocess.run', return_value=result):
            with self.assertRaisesRegex(RuntimeError, 'identity mismatch'):
                self.worker().wait_ssh()

    def test_repeated_probe_failure_remains_bounded(self):
        with patch('install.subprocess.run', side_effect=subprocess.TimeoutExpired('ssh', 15)), \
                patch('install.time.sleep'), patch('install.time.monotonic', side_effect=[0, 0, 301]):
            with self.assertRaisesRegex(RuntimeError, 'startup timed out'):
                self.worker().wait_ssh()


if __name__ == '__main__':
    unittest.main()
