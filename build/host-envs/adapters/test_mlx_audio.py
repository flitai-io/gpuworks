"""python3 -m unittest discover -s build/host-envs/adapters (no dependencies)."""
import queue
import types
import unittest

from gpuworks_adapters.mlx_audio import preload


class FakeBroker:
    """The part of mlx_audio.server_inference.InferenceBroker preload uses."""

    def __init__(self, *chunks):
        self.chunks, self.submitted = chunks, []

    def submit(self, *, endpoint_kind, model_name, payload):
        self.submitted.append((endpoint_kind, model_name, payload))
        results = queue.Queue()
        for kind, error in self.chunks:
            results.put(types.SimpleNamespace(kind=kind, error=error))
        return types.SimpleNamespace(result_queue=results)


class PreloadTest(unittest.TestCase):
    def test_loads_through_the_broker_and_waits_until_it_is_done(self):
        broker = FakeBroker(("done", None))
        preload(broker, "/models/tts")
        self.assertEqual(broker.submitted, [("model-load", "/models/tts", None)])

    def test_a_model_that_fails_to_load_stops_the_start(self):
        broker = FakeBroker(("error", ValueError("bad config")), ("done", None))
        with self.assertRaisesRegex(ValueError, "bad config"):
            preload(broker, "/models/tts")


if __name__ == "__main__":
    unittest.main()
