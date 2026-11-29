"""Unavailable evidence must never count as an unchanged host network."""
import copy
import unittest
from compare_network import compare


def baseline():
    value = {'boot_id': 'boot', 'network_namespace': 'net:[1]', 'dockerd': []}
    for name in ('docker_services', 'links', 'addresses', 'routes', 'bridge_members', 'iptables', 'nftables'):
        value[name] = {'exit_code': 0, 'truncated': False,
                       'output': '[]' if name not in ('docker_services', 'iptables') else ''}
    return value


class NetworkEvidenceTest(unittest.TestCase):
    def test_identical_capture_errors_are_not_proof(self):
        value = baseline()
        value['nftables'] = {'error': 'executable unavailable'}
        with self.assertRaisesRegex(RuntimeError, 'missing complete network evidence'):
            compare(value, copy.deepcopy(value))

    def test_truncated_capture_is_rejected(self):
        value = baseline()
        value['iptables']['truncated'] = True
        with self.assertRaisesRegex(RuntimeError, 'missing complete network evidence'):
            compare(value, copy.deepcopy(value))

    def test_firewall_chain_order_remains_significant(self):
        before, after = baseline(), baseline()
        before['iptables']['output'] = '-A FORWARD -j DOCKER-USER\n-A FORWARD -j DOCKER'
        after['iptables']['output'] = '-A FORWARD -j DOCKER\n-A FORWARD -j DOCKER-USER'
        self.assertEqual(compare(before, after), ['iptables'])


if __name__ == '__main__':
    unittest.main()
