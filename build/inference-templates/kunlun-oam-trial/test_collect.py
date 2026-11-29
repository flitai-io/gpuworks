import json
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from collect import collect, xdr_character_device


class RankLogTest(unittest.TestCase):
    def test_xdr_matches_the_agent_character_device_check(self):
        checks = {}
        with TemporaryDirectory() as directory:
            path = Path(directory) / 'xdrdrv'
            self.assertFalse(xdr_character_device(path, checks))
            path.symlink_to('/dev/null')
            self.assertFalse(xdr_character_device(path, checks))
            self.assertTrue(xdr_character_device('/dev/null', checks))
        with patch('collect.os.lstat', side_effect=PermissionError()):
            self.assertIsNone(xdr_character_device('/dev/xdrdrv', checks))
        self.assertEqual(checks, {'xdr_device': 'PermissionError'})

    def test_file_is_scoped_and_secrets_and_request_text_are_omitted(self):
        args = SimpleNamespace(instance='inst-1', deployment=7, minutes=45,
                               socket='/tmp/trial.sock', include_engine_log=False)
        cid = 'c' * 64
        def fake_read(cmd):
            if cmd[0] == 'xpu-smi':
                return 'ok', '<root><driver_version>5</driver_version><gpu id="03"><product_name>P800 OAM</product_name></gpu></root>'
            self.assertEqual(cmd[:3], ['docker', '--host', 'unix:///tmp/trial.sock'])
            if cmd[3] == 'ps':
                self.assertIn('label=gpuworks.instance=inst-1', cmd)
                self.assertIn('label=gpuworks.deployment=7', cmd)
                return 'ok', cid
            self.assertEqual(cmd[-1], cid)
            if cmd[3] == 'inspect':
                return 'ok', json.dumps([{'Config':{'Labels':{'gpuworks.node':'node-a'},
                    'Cmd':['--node-rank','1','--headless','--api-key','secret'],
                    'Env':['TOKEN=secret','XPU_VISIBLE_DEVICES=0,1']},'State':{},'HostConfig':{}}])
            self.assertIn('45m', cmd)
            return 'ok', '2026-11-29T01:00:00Z rank 1 BKCL ConfidentialCustomerError: customer-prompt'
        with patch('collect.read', side_effect=fake_read):
            result = collect(args)
        self.assertNotIn('secret', json.dumps(result))
        self.assertNotIn('ConfidentialCustomer', json.dumps(result))
        self.assertIn('exception', result['events'][0]['signals'])
        self.assertNotIn('customer-prompt', json.dumps(result))
        self.assertEqual(result['container']['flags'], {'--node-rank':'1'})
        self.assertEqual(result['events'][0]['rank'], '1')
        self.assertIn('BKCL', result['events'][0]['signals'])

    def test_lost_instance_never_selects_another_container(self):
        args = SimpleNamespace(instance='inst-lost', deployment=7, minutes=45, socket='/tmp/trial.sock')
        for ids in ('', 'a'*64+'\n'+'b'*64):
            with patch('collect.read', return_value=('ok',ids)) as read:
                result = collect(args)
                self.assertEqual(result['checks']['find_container'],'no unique matching container')
                self.assertEqual(read.call_args.args[0][3],'ps')
                self.assertNotIn('engine_log',result)
