#!/usr/bin/env python3
"""Unit tests for MiniCPM-o 5.5 NVIDIA 1-card full-duplex realtime shim."""
from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import build
import nv_realtime_shim


class NvidiaDuplexShimTest(unittest.TestCase):
    def test_sanitize_empty_session_update_from_playground(self) -> None:
        raw = json.dumps({"type": "session.update", "model": "MiniCPM-o-5_5", "session": {}})
        forward, reply = nv_realtime_shim.sanitize_client_event(raw)
        self.assertIsNone(forward)
        self.assertIsNotNone(reply)
        ack = json.loads(reply)
        self.assertEqual(ack["type"], "session.updated")

    def test_sanitize_session_update_strips_unsupported_fields(self) -> None:
        raw = json.dumps({
            "type": "session.update",
            "event_id": "evt_1",
            "model": "MiniCPM-o-5_5",
            "session": {
                "instructions": "Speak concisely.",
                "modalities": ["text", "audio"],
                "voice": "alloy",
            },
        })
        forward, reply = nv_realtime_shim.sanitize_client_event(raw)
        self.assertIsNone(reply)
        out = json.loads(forward)
        self.assertEqual(out, {
            "type": "session.update",
            "event_id": "evt_1",
            "session": {"instructions": "Speak concisely."},
        })

    def test_swallows_non_duplex_commit_and_create(self) -> None:
        for ev in ("response.create", "input_audio_buffer.commit"):
            forward, reply = nv_realtime_shim.sanitize_client_event(json.dumps({"type": ev}))
            self.assertIsNone(forward)
            self.assertIsNone(reply)

    def test_http_health_and_models(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            ready = Path(td) / "ready.json"
            status, _ = nv_realtime_shim.build_http_response("/health", str(ready), "MiniCPM-o-5_5")
            self.assertEqual(status, 503)
            ready.write_text('{"ok": true}', encoding="utf-8")
            status, _ = nv_realtime_shim.build_http_response("/health", str(ready), "MiniCPM-o-5_5")
            self.assertEqual(status, 200)
            status, body = nv_realtime_shim.build_http_response("/v1/models", str(ready), "MiniCPM-o-5_5")
            self.assertEqual(status, 200)
            self.assertEqual(json.loads(body)["data"][0]["id"], "MiniCPM-o-5_5")
            self.assertIsNone(nv_realtime_shim.build_http_response("/v1/realtime?model=x", str(ready), "MiniCPM-o-5_5"))

    def test_tarball_deterministic(self) -> None:
        self.assertEqual(build.build_payload(), build.build_payload())


if __name__ == "__main__":
    unittest.main()
