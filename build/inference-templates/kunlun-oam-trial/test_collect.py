import json
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from collect import (
    collect,
    container_facts,
    engine_startup_facts,
    graph_request,
    mamba_diagnosis,
    startup_diagnosis,
    xdr_character_device,
)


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
                    'Cmd':['--node-rank','1','--max_num_seqs=16','--max-num-seqs','32','--headless','--api-key','secret'],
                    'Env':['TOKEN=secret','XPU_VISIBLE_DEVICES=0,1']},'State':{},'HostConfig':{}}])
            self.assertIn('45m', cmd)
            return 'ok', '2026-11-29T01:00:00Z rank 1 BKCL ConfidentialCustomerError: customer-prompt'
        with patch('collect.read', side_effect=fake_read):
            result = collect(args)
        self.assertNotIn('secret', json.dumps(result))
        self.assertNotIn('ConfidentialCustomer', json.dumps(result))
        self.assertIn('exception', result['events'][0]['signals'])
        self.assertEqual(result['container']['max_num_seqs_arguments'], ['16', '32'])
        self.assertNotIn('customer-prompt', json.dumps(result))
        self.assertEqual(result['container']['flags'], {'--node-rank':'1', '--max-num-seqs':'32'})
        self.assertEqual(result['events'][0]['rank'], '1')
        self.assertIn('BKCL', result['events'][0]['signals'])

    def test_mamba_failure_prints_only_observed_numbers_and_recovery(self):
        line = 'ValueError: max_num_seqs (1024) exceeds available Mamba cache blocks (604). private'
        result = mamba_diagnosis(line)
        self.assertEqual((result['max_num_seqs'], result['available_blocks']), (1024, 604))
        self.assertIn('32', result['action'])
        self.assertNotIn('private', json.dumps(result))
        self.assertIn('0。', mamba_diagnosis(line.replace('(604)', '(0)'))['action'])
        self.assertIn(' 8 ', mamba_diagnosis(line.replace('(604)', '(8)'))['action'])
        self.assertIsNone(mamba_diagnosis('initializing Mamba cache blocks'))
        self.assertIsNone(mamba_diagnosis(line.replace('(1024)', '(32)')))

    def test_log_graph_and_requested_graph_have_distinct_sources(self):
        cli = graph_request('{"cudagraph_mode":"PIECEWISE","cudagraph_capture_sizes":[1],"key":"private"}')
        self.assertEqual(cli, {'mode':'PIECEWISE', 'capture_sizes':[1]})
        self.assertEqual(graph_request('bad'), {'parsed':False})
        log = "Initializing a V1 LLM engine (v0.25.1) with config: compilation_config={'cudagraph_mode': <CUDAGraphMode.FULL: 2>}"
        self.assertEqual(engine_startup_facts(log), {'initial_graph_mode':'FULL', 'vllm_version':'0.25.1'})
        self.assertEqual(engine_startup_facts("Available KV cache memory: 9.04 GiB\nGPU KV cache size: 142,688 tokens"),
                         {'available_kv_gib':9.04, 'kv_capacity_tokens':142688})
        self.assertEqual(engine_startup_facts("non-default args: cudagraph_mode=PIECEWISE"), {})

    def test_other_causes_require_specific_evidence(self):
        self.assertIsNone(startup_diagnosis('BKCL initialized', {'OOMKilled': False}))
        self.assertEqual(startup_diagnosis('', {'OOMKilled': True})['code'], 'CONTAINER_OOM_KILLED')
        self.assertEqual(startup_diagnosis('RuntimeError: XPU out of memory', {})['code'], 'DEVICE_OUT_OF_MEMORY')
        self.assertEqual(startup_diagnosis('BKCL init failed', {})['code'], 'COLLECTIVE_FAILURE')

    def test_container_facts_handles_null_or_missing_labels(self):
        for config in ({'Labels': None}, {}):
            with self.subTest(config=config):
                facts = container_facts({'Config': config, 'HostConfig': {}, 'State': {}})
                self.assertIsNone(facts['node'])

    def test_lost_instance_never_selects_another_container(self):
        args = SimpleNamespace(instance='inst-lost', deployment=7, minutes=45, socket='/tmp/trial.sock')
        for ids in ('', 'a'*64+'\n'+'b'*64):
            with patch('collect.read', return_value=('ok',ids)) as read:
                result = collect(args)
                self.assertEqual(result['checks']['find_container'],'no unique matching container')
                self.assertEqual(read.call_args.args[0][3],'ps')
                self.assertNotIn('engine_log',result)
