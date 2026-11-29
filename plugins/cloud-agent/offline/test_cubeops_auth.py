"""A fresh Cube deployment must not retain the vendor's default login."""
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import urllib.error

# The staging process puts these runtime helpers beside guest_install.py.
import sys
sys.path.append(str(Path(__file__).resolve().parent.parent / 'runtime'))
from guest_install import secure_cubeops


class AdminBootstrapTest(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        (self.root / 'private.json').write_text(json.dumps({'CUBE_OPS_ADMIN_PASSWORD': 'generated-secret'}))
        self.calls = []

    def check(self, replies):
        replies = iter(replies)

        def open_request(request, timeout):
            self.calls.append((request.full_url.rsplit('/', 1)[-1], json.loads(request.data)))
            status, body = next(replies)
            if status >= 400:
                raise urllib.error.HTTPError(request.full_url, status, 'error', {}, None)
            response = io.BytesIO(json.dumps(body).encode() if body else b'')
            response.status = status
            return response

        with patch('guest_install.ROOT', self.root), patch('guest_install.owned_guest'), \
                patch('urllib.request.OpenerDirector.open', side_effect=open_request):
            secure_cubeops()

    def test_initial_password_is_changed_and_both_credentials_are_checked(self):
        self.check([(401, {}), (200, {'accessToken': 'old-token'}), (204, {}),
                    (200, {'accessToken': 'new-token'}), (401, {})])
        self.assertEqual(self.calls[2], ('change-password',
                         {'oldPassword': 'admin', 'newPassword': 'generated-secret'}))
        self.assertTrue((self.root / 'cubeops-auth-verification.json').is_file())

    def test_completed_change_can_be_verified_without_replacing_password(self):
        self.check([(200, {'accessToken': 'new-token'}), (401, {})])
        self.assertEqual([path for path, _ in self.calls], ['login', 'login'])

    def test_server_error_does_not_trigger_default_password_change(self):
        with self.assertRaisesRegex(RuntimeError, 'verification failed'):
            self.check([(500, {})])
        self.assertEqual(len(self.calls), 1)
        self.assertFalse((self.root / 'cubeops-auth-verification.json').exists())

    def test_default_password_still_accepted_is_not_success(self):
        with self.assertRaisesRegex(RuntimeError, 'not rejected'):
            self.check([(200, {'accessToken': 'new-token'}), (200, {'accessToken': 'unexpected'})])
        self.assertFalse((self.root / 'cubeops-auth-verification.json').exists())


if __name__ == '__main__':
    unittest.main()
