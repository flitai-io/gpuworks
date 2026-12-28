"""Unit tests for the DeepSeek-V4.1-Flash-1017 Ascend 910B 1P1D launcher."""

import json
import unittest

import build
import launch


def _platform_argv(role: str, rank: int, headless: bool) -> list[str]:
    kv_role = "kv_producer" if role == "prefill" else "kv_consumer"
    kv_cfg = json.dumps(
        {
            "kv_connector": "MooncakeConnectorV1",
            "kv_role": kv_role,
            "kv_port": "30101",
            "kv_connector_extra_config": {
                "prefill": {"tp_size": 16, "dp_size": 1},
                "decode": {"tp_size": 16, "dp_size": 1},
            },
        }
    )
    args = [
        "/model",
        "--served-model-name",
        "deepseek-v41-flash",
    ]
    if not headless:
        args.extend(["--host", "127.0.0.1", "--port", "30000"])
    args.extend(
        [
            "--tensor-parallel-size",
            "16",
            "--distributed-executor-backend",
            "mp",
            "--nnodes",
            "2",
            "--node-rank",
            str(rank),
        ]
    )
    if headless:
        args.append("--headless")
    args.extend(
        [
            "--master-addr",
            "10.0.0.10",
            "--master-port",
            "29500",
            "--kv-transfer-config",
            kv_cfg,
            "--trust-remote-code",
            "--quantization",
            "ascend",
            "--max-model-len",
            "1048576",
        ]
    )
    return args


def _flag_value(argv: list[str], flag: str) -> str:
    idx = argv.index(flag)
    return argv[idx + 1]


class LaunchTest(unittest.TestCase):
    def test_prefill_leader(self):
        cmd = launch.build_vllm_argv(_platform_argv("prefill", 0, False), vllm_bin="/usr/local/bin/vllm")
        self.assertEqual(cmd[:3], ["/usr/local/bin/vllm", "serve", "/model"])
        self.assertEqual(_flag_value(cmd, "--host"), "127.0.0.1")
        self.assertEqual(_flag_value(cmd, "--port"), "30000")
        self.assertNotIn("--headless", cmd)
        self.assertEqual(_flag_value(cmd, "--tensor-parallel-size"), "2")
        self.assertEqual(_flag_value(cmd, "--data-parallel-size"), "1")
        self.assertEqual(_flag_value(cmd, "--prefill-context-parallel-size"), "8")
        self.assertEqual(_flag_value(cmd, "--nnodes"), "2")
        self.assertEqual(_flag_value(cmd, "--node-rank"), "0")
        self.assertEqual(_flag_value(cmd, "--master-addr"), "10.0.0.10")
        self.assertEqual(_flag_value(cmd, "--master-port"), "29500")
        self.assertEqual(_flag_value(cmd, "--gpu-memory-utilization"), "0.95")
        self.assertIn("--enforce-eager", cmd)
        self.assertIn("--swa-bounded-replay", cmd)
        self.assertIn("--trust-remote-code", cmd)
        self.assertEqual(_flag_value(cmd, "--max-model-len"), "1048576")
        self.assertEqual(
            json.loads(_flag_value(cmd, "--engram-config")),
            {"cpu_offload": True, "dp_shared_memory": False, "use_thp": True},
        )
        kv = json.loads(_flag_value(cmd, "--kv-transfer-config"))
        self.assertEqual(kv["kv_connector"], "MooncakeHybridConnector")
        self.assertEqual(kv["kv_role"], "kv_producer")
        self.assertEqual(kv["kv_port"], "30101")
        self.assertEqual(kv["kv_connector_extra_config"], {"prefill": {"dp_size": 1, "tp_size": 2}, "decode": {"dp_size": 8, "tp_size": 2}})

    def test_prefill_follower(self):
        cmd = launch.build_vllm_argv(_platform_argv("prefill", 1, True), vllm_bin="/usr/local/bin/vllm")
        self.assertIn("--headless", cmd)
        self.assertNotIn("--host", cmd)
        self.assertNotIn("--port", cmd)
        self.assertEqual(_flag_value(cmd, "--node-rank"), "1")
        self.assertEqual(_flag_value(cmd, "--prefill-context-parallel-size"), "8")

    def test_decode_leader(self):
        cmd = launch.build_vllm_argv(_platform_argv("decode", 0, False), vllm_bin="/usr/local/bin/vllm")
        self.assertEqual(_flag_value(cmd, "--host"), "127.0.0.1")
        self.assertEqual(_flag_value(cmd, "--port"), "30000")
        self.assertNotIn("--headless", cmd)
        self.assertNotIn("--data-parallel-start-rank", cmd)
        self.assertEqual(_flag_value(cmd, "--tensor-parallel-size"), "2")
        self.assertEqual(_flag_value(cmd, "--data-parallel-size"), "8")
        self.assertEqual(_flag_value(cmd, "--data-parallel-size-local"), "4")
        self.assertEqual(_flag_value(cmd, "--data-parallel-address"), "10.0.0.10")
        self.assertEqual(_flag_value(cmd, "--data-parallel-rpc-port"), "29500")
        self.assertIn("--no-data-parallel-hybrid-lb", cmd)
        self.assertEqual(_flag_value(cmd, "--gpu-memory-utilization"), "0.92")
        self.assertEqual(
            json.loads(_flag_value(cmd, "--engram-config")),
            {"cpu_offload": True, "dp_shared_memory": True},
        )
        self.assertEqual(
            json.loads(_flag_value(cmd, "--compilation-config")),
            {"cudagraph_mode": "FULL_DECODE_ONLY"},
        )
        kv = json.loads(_flag_value(cmd, "--kv-transfer-config"))
        self.assertEqual(kv["kv_connector"], "MooncakeHybridConnector")
        self.assertEqual(kv["kv_role"], "kv_consumer")
        self.assertEqual(kv["kv_port"], "30101")

    def test_decode_follower(self):
        cmd = launch.build_vllm_argv(_platform_argv("decode", 1, True), vllm_bin="/usr/local/bin/vllm")
        self.assertIn("--headless", cmd)
        self.assertNotIn("--host", cmd)
        self.assertNotIn("--port", cmd)
        self.assertEqual(_flag_value(cmd, "--data-parallel-start-rank"), "4")
        self.assertEqual(_flag_value(cmd, "--data-parallel-size"), "8")

    def test_rejects_mismatched_rank_and_headless(self):
        with self.assertRaises(ValueError):
            launch.build_vllm_argv(_platform_argv("prefill", 0, True), vllm_bin="/usr/local/bin/vllm")

    def test_archive_is_deterministic_and_matches_committed(self):
        self.assertEqual(build.build_bytes(), build.build_bytes())
        self.assertEqual(build.main(["--check"]), 0)


if __name__ == "__main__":
    unittest.main()
