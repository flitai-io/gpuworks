"""Dependency-free regressions for the reviewed fixed-source compatibility patch.

Usage: python3 test_small_context.py /path/to/patched/hermes-agent
The real edited guard functions are AST-compiled with their external discovery
functions stubbed. This is not a full AIAgent/model/GPU integration test.
"""
import ast
import contextvars
import logging
import os
from pathlib import Path
import sys
from types import SimpleNamespace
import unittest
from unittest.mock import patch
from typing import Any, Optional

ROOT = Path(sys.argv.pop(1)).resolve()
sys.path.insert(0, str(ROOT))
from agent.small_context_compat import (  # noqa: E402
    allow_small_primary_context,
    allow_small_compression_context,
    same_route,
)


def function(file, name, namespace):
    tree = ast.parse((ROOT / file).read_text(), filename=file)
    node = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == name)
    namespace = dict(namespace)
    exec(compile(ast.Module(body=[node], type_ignores=[]), file, "exec"), namespace)
    return namespace[name]


class SmallContextTests(unittest.TestCase):
    def setUp(self):
        self.route = {"model": "served-model", "provider": "custom", "base_url": "http://broker:28842/v1", "api_key": "fixture-key"}

    def primary(self, observed=16384, configured=16384, provider="custom"):
        agent = SimpleNamespace(
            context_compressor=SimpleNamespace(context_length=observed),
            _config_context_length=configured, provider=provider,
            _ollama_num_ctx=None, base_url="http://broker:28842/v1", model="served-model")
        guard = function("agent/agent_init.py", "_enforce_minimum_context", {
            "MINIMUM_CONTEXT_LENGTH": 64000, "is_local_endpoint": lambda value: False})
        return guard(agent)

    def test_default_64k_and_existing_lmstudio_exception_unchanged(self):
        with patch.dict(os.environ, {"HERMES_ALLOW_SMALL_CONTEXT": "0"}):
            with self.assertRaises(ValueError):
                self.primary()
            self.primary(64000, 64000)
            self.primary(provider="lmstudio")
        for value in ("", "true", "yes"):
            with patch.dict(os.environ, {"HERMES_ALLOW_SMALL_CONTEXT": value}):
                with self.assertRaises(ValueError):
                    self.primary()

    def test_explicit_opt_in_uses_real_typed_window(self):
        with patch.dict(os.environ, {"HERMES_ALLOW_SMALL_CONTEXT": "1"}):
            self.primary()
            self.primary(64000, 64000)
            for observed, configured in ((None, 16384), (0, 16384), (True, True),
                                         (16384, True), (16384, 16384.0),
                                         (16384, "16384"), (8192, 8192),
                                         (16384, 64000), (64000, 16384)):
                with self.subTest(observed=observed, configured=configured):
                    with self.assertRaises(ValueError):
                        self.primary(observed, configured)

    def test_aux_only_same_route_and_credential_can_share_small_window(self):
        with patch.dict(os.environ, {"HERMES_ALLOW_SMALL_CONTEXT": "1"}):
            normalized = dict(self.route, base_url="http://BROKER:28842/v1/")
            self.assertTrue(same_route(self.route, normalized))
            self.assertTrue(allow_small_compression_context(16384, 16384, 16384, self.route, normalized))
            for key, value in (("model", "other"), ("provider", "openai"),
                               ("base_url", "http://other/v1"), ("api_key", "other-key")):
                route = dict(self.route, **{key: value})
                self.assertFalse(allow_small_compression_context(16384, 16384, 16384, self.route, route))
                # An independent 64k auxiliary model keeps the official behavior.
                self.assertFalse(allow_small_compression_context(64000, 16384, 16384, self.route, route))
            for observed in (None, 0, True, 16384.0, 64000):
                with self.assertRaises(ValueError):
                    allow_small_compression_context(observed, 16384, 16384, self.route, self.route)

    def test_runtime_fallback_guard_uses_context_local_facts_only(self):
        main = dict(self.route, context_length=16384, config_context_length=16384)
        guard = function("agent/auxiliary_client.py", "_context_too_small", {
            "Any": Any, "Optional": Optional, "os": os, "logger": logging.getLogger("compat-test"),
            "_normalize_main_runtime": lambda value: main,
            "_candidate_context_window": lambda *args, **kwargs: 16384,
            "_fallback_entry_api_key": lambda entry: entry.get("api_key", ""),
        })
        with patch.dict(os.environ, {"HERMES_ALLOW_SMALL_CONTEXT": "0"}):
            self.assertIsNotNone(guard(self.route, "custom", "served-model", 64000, task="compression", label="same"))
        with patch.dict(os.environ, {"HERMES_ALLOW_SMALL_CONTEXT": "1"}):
            self.assertIsNone(guard(self.route, "custom", "served-model", 64000, task="compression", label="same"))
            other = dict(self.route, base_url="http://other/v1")
            self.assertIsNotNone(guard(other, "custom", "served-model", 64000, task="compression", label="other"))
            main["config_context_length"] = True
            with self.assertRaises(ValueError):
                guard(self.route, "custom", "served-model", 64000, task="compression", label="same")

    def test_normalization_keeps_only_actual_integer_context_facts(self):
        normalize = function("agent/auxiliary_client.py", "_normalize_main_runtime", {
            "Any": Any, "Optional": Optional,
            "_RUNTIME_MAIN_CONTEXT": contextvars.ContextVar("test-main", default=None),
            "_MAIN_RUNTIME_CONTEXT_FIELDS": tuple(self.route),
        })
        self.assertEqual(normalize(dict(self.route, context_length=16384, config_context_length=16384))["context_length"], 16384)
        for value in (True, "16384", 16384.0, None):
            self.assertFalse("context_length" in normalize(dict(self.route, context_length=value)))

    def test_actual_resolver_validates_raw_values_before_coercion(self):
        tree = ast.parse((ROOT / "agent/agent_init.py").read_text())
        node = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "_resolve_context_length")
        # Execute the actual resolver prefix through its original int conversion;
        # later route discovery has no bearing on raw configuration validation.
        stop = next(i for i, n in enumerate(node.body) if isinstance(n, ast.Try) and "get_compatible_custom_providers" in ast.unparse(n))
        node.body = node.body[:stop]
        def cfg_get(config, *keys, default=None):
            for key in keys:
                config = config.get(key, {})
            return config or default
        ns = dict(cfg_get=cfg_get, _warn_invalid_config_int=lambda *a, **kw: None)
        exec(compile(ast.Module(body=[node], type_ignores=[]), "resolver", "exec"), ns)
        resolve = ns["_resolve_context_length"]
        with patch.dict(os.environ, HERMES_ALLOW_SMALL_CONTEXT="1"):
            resolve(SimpleNamespace(), {"model": {"context_length": 16384}}, "")
            for value in (None, True, 16384.8, "16384", 8192):
                with self.subTest(value=value):
                    with self.assertRaises(ValueError):
                        resolve(SimpleNamespace(), {"model": {"context_length": value}}, "")
            with self.assertRaises(ValueError):
                resolve(SimpleNamespace(), {"model": {"context_length": 16384}, "auxiliary": {"compression": {"context_length": "16384"}}}, "")
        with patch.dict(os.environ, HERMES_ALLOW_SMALL_CONTEXT="0"):
            resolve(SimpleNamespace(), {"model": {"context_length": "16384"}}, "")

    def test_real_aux_feasibility_guard_and_summary_snapshot_are_wired(self):
        tree = ast.parse((ROOT / "agent/conversation_compression.py").read_text())
        fn = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "check_compression_model_feasibility")
        calls = [n for n in ast.walk(fn) if isinstance(n, ast.Call) and isinstance(n.func, ast.Name)]
        self.assertTrue(any(n.func.id == "allow_small_compression_context" for n in calls))
        self.assertTrue(any(isinstance(n, ast.If) and "_allow_small_aux_context" in ast.unparse(n.test) for n in ast.walk(fn)))
        source = (ROOT / "agent/context_compressor.py").read_text()
        self.assertTrue('"config_context_length": getattr(self, "_config_context_length", None)' in source)
        self.assertTrue('"context_length": getattr(self, "context_length", None)' in source)
        # The official constant is never relaxed globally.
        metadata = (ROOT / "agent/model_metadata.py").read_text()
        self.assertTrue("MINIMUM_CONTEXT_LENGTH = 64_000" in metadata)


if __name__ == "__main__":
    unittest.main(verbosity=2)
