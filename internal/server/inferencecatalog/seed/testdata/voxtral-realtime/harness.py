"""Bounded offline harness for the Voxtral realtime end-of-audio fix.

The harness executes the verbatim upstream vLLM sources kept as digest-pinned
test fixtures (voxtral_realtime.py and the realtime websocket connection.py)
with stubbed vllm/mistral_common/numpy dependencies, and drives them through
the reported defect scenarios:

  - audio stream ending without trailing silence must flush the partial final
    frame instead of dropping the tail words;
  - a final-only input_audio_buffer.commit must start generation so the client
    receives transcription.delta events followed by transcription.done;
  - connection teardown must not return while the generation task is still
    running, and the model-side stream adapter must cancel AND gather its
    feeder tasks.

Every line of output is either "OK <scenario>" or
"DEFECT <scenario> <defect-id>: <detail>"; the process exits non-zero if any
scenario reports a defect. The Go test asserts which scenarios must report a
defect on the pristine fixtures (the bug being fixed) and that all scenarios
pass on the patched sources.
"""

import argparse
import asyncio
import base64 as stdlib_base64
import contextlib
import importlib.util
import json
import struct
import sys
import types
from collections.abc import AsyncGenerator
from http import HTTPStatus
from uuid import uuid4

from audio_scenarios import (
    BUFFER_SCENARIOS, STREAM_SCENARIOS, SCENARIO_TIMEOUT_S, Defect, _LOGGER, _NPShim, load_class,
)

# --- RealtimeConnection scenarios -------------------------------------------


class _WebSocketDisconnect(Exception):
    pass


class _Event:
    event_type = ""

    def model_dump_json(self):
        return json.dumps({"type": self.event_type, **self.__dict__})


class _SessionCreated(_Event):
    event_type = "session.created"


class _TranscriptionDelta(_Event):
    event_type = "transcription.delta"

    def __init__(self, delta=""):
        self.delta = delta


class _TranscriptionDone(_Event):
    event_type = "transcription.done"

    def __init__(self, text="", usage=None):
        self.text = text
        self.usage = usage

    def model_dump_json(self):
        return json.dumps({
            "type": self.event_type,
            "text": self.text,
            "usage": vars(self.usage) if self.usage is not None else None,
        })


class _ErrorEvent(_Event):
    event_type = "error"

    def __init__(self, error="", code=None):
        self.error = error
        self.code = code


class _InputAudioBufferAppend:
    def __init__(self, type=None, audio=None, **rest):
        self.audio = audio


class _InputAudioBufferCommit:
    def __init__(self, type=None, final=False, **rest):
        self.final = final


class _UsageInfo:
    def __init__(self, prompt_tokens=0, completion_tokens=0, total_tokens=0):
        self.prompt_tokens = prompt_tokens
        self.completion_tokens = completion_tokens
        self.total_tokens = total_tokens


class _ValidationError(Exception):
    def __init__(self, message, parameter=None, value=None):
        super().__init__(message)


class _ErrorResponse:
    def __init__(self, message):
        self.error = types.SimpleNamespace(message=message)


def install_fake_vllm_sampling_params():
    module = types.ModuleType("vllm")
    sampling = types.ModuleType("vllm.sampling_params")

    class _RequestOutputKind:
        DELTA = "delta"

    class _SamplingParams:
        @classmethod
        def from_optional(cls, **kwargs):
            return types.SimpleNamespace(**kwargs)

    sampling.RequestOutputKind = _RequestOutputKind
    sampling.SamplingParams = _SamplingParams
    sys.modules.setdefault("vllm", module)
    sys.modules["vllm.sampling_params"] = sampling


class _FakeOutput:
    def __init__(self, text, token_ids, prompt_token_ids):
        self.outputs = [types.SimpleNamespace(text=text, token_ids=token_ids)]
        self.prompt_token_ids = prompt_token_ids


class _FakeEngineClient:
    def __init__(self):
        self.generated = []
        self.aborted = []

    async def generate(self, prompt, sampling_params, request_id):
        self.generated.append(request_id)
        index = 0
        async for _ in prompt:
            if request_id in self.aborted:
                return
            yield _FakeOutput(f"w{index} ", [1000 + index], [1, 2, 3])
            index += 1

    async def abort(self, request_id):
        # v0.34.0 cleanup aborts the engine request before cancelling the task.
        self.aborted.append(request_id)


class _FakeServing:
    def __init__(self):
        self.engine_client = _FakeEngineClient()
        self.model_cls = types.SimpleNamespace(realtime_max_tokens=16)

    def _is_model_supported(self, model):
        return True

    def create_error_response(self, message, err_type, status_code, param):
        return _ErrorResponse(message)

    def transcribe_realtime(self, audio_stream, input_stream):
        # Matches the real serving method: a plain function returning an async
        # generator, which start_generation passes straight to engine.generate.
        async def gen():
            async for chunk in audio_stream:
                yield chunk

        return gen()


class _FakeWebSocket:
    def __init__(self, inbound):
        self.inbound = list(inbound)
        self.sent = []
        self.accepted = False
        self._release = asyncio.Event()

    async def accept(self):
        self.accepted = True

    async def receive_text(self):
        if self.inbound:
            return self.inbound.pop(0)
        await self._release.wait()
        raise _WebSocketDisconnect()

    async def send_text(self, data):
        self.sent.append(json.loads(data))

    def disconnect(self):
        self._release.set()


def append_event(sample_count=640):
    pcm = struct.pack("<%dh" % sample_count, *([100] * sample_count))
    return json.dumps(
        {"type": "input_audio_buffer.append", "audio": stdlib_base64.b64encode(pcm).decode()}
    )


SESSION_UPDATE = json.dumps({"type": "session.update", "model": "voxtral-realtime"})
COMMIT = json.dumps({"type": "input_audio_buffer.commit"})
COMMIT_FINAL = json.dumps({"type": "input_audio_buffer.commit", "final": True})


def load_connection_class():
    np = _NPShim()
    namespace = {
        "asyncio": asyncio,
        "contextlib": contextlib,
        "json": json,
        "np": np,
        "base64": stdlib_base64,
        "envs": types.SimpleNamespace(VLLM_MAX_AUDIO_CLIP_FILESIZE_MB=25),
        "ErrorResponse": _ErrorResponse,
        "UsageInfo": _UsageInfo,
        "VLLMValidationError": _ValidationError,
        "logger": _LOGGER,
        "ErrorEvent": _ErrorEvent,
        "InputAudioBufferAppend": _InputAudioBufferAppend,
        "InputAudioBufferCommit": _InputAudioBufferCommit,
        "SessionCreated": _SessionCreated,
        "TranscriptionDelta": _TranscriptionDelta,
        "TranscriptionDone": _TranscriptionDone,
        "WebSocketDisconnect": _WebSocketDisconnect,
        "WebSocket": object,
        "OpenAIServingRealtime": object,
        "HTTPStatus": HTTPStatus,
        "uuid4": uuid4,
        "AsyncGenerator": AsyncGenerator,
    }
    return namespace


def new_connection(path, inbound):
    """Build a RealtimeConnection whose cleanup records, at the moment it
    returns, whether the generation task had finished. Cancelling the task
    without awaiting it leaves it pending at that point, whichever way the
    source awaits (asyncio.gather in the patched v0.23.0/v0.30.0 sources, a
    plain await in upstream v0.34.0)."""
    install_fake_vllm_sampling_params()
    namespace = load_connection_class()
    cls = load_class(path, "RealtimeConnection", namespace)
    websocket = _FakeWebSocket(inbound)
    connection = cls(websocket, _FakeServing())
    connection.generation_done_at_cleanup = None
    cleanup = connection.cleanup

    async def observed_cleanup():
        await cleanup()
        generation = connection.generation_task
        connection.generation_done_at_cleanup = generation is None or generation.done()

    connection.cleanup = observed_cleanup
    return connection, websocket


def require_generation_cleanup(connection, detail):
    if connection.generation_task is None:
        raise Defect("cleanup-does-not-await-generation", "generation never started after commit")
    if not connection.generation_done_at_cleanup:
        raise Defect("cleanup-does-not-await-generation", detail)
    if REQUIRE_ENGINE_ABORT:
        engine = connection.serving.engine_client
        if len(engine.generated) != 1 or engine.aborted != engine.generated:
            raise Defect(
                "incorrect-engine-abort",
                f"expected one abort for the active request, got {engine.aborted} "
                f"for {engine.generated}",
            )


async def run_connection(path, inbound, wait_for):
    connection, websocket = new_connection(path, inbound)
    task = asyncio.ensure_future(connection.handle_connection())
    deadline = asyncio.get_event_loop().time() + 1.0
    while not wait_for(websocket) and asyncio.get_event_loop().time() < deadline:
        await asyncio.sleep(0.01)
    websocket.disconnect()
    await asyncio.wait_for(task, SCENARIO_TIMEOUT_S)
    return connection, websocket


def event_types(websocket):
    return [event.get("type") for event in websocket.sent]


async def scenario_connection_final_commit_only(path):
    def done_seen(ws):
        return "transcription.done" in event_types(ws)

    connection, websocket = await run_connection(
        path, [SESSION_UPDATE, append_event(), COMMIT_FINAL], done_seen
    )
    types_seen = event_types(websocket)
    if "transcription.done" not in types_seen:
        raise Defect(
            "missing-completion-event",
            f"final-only commit produced no transcription events: {types_seen}",
        )
    if types_seen[0] != "session.created":
        raise Defect("missing-completion-event", f"first event is {types_seen[0]}")
    done_index = types_seen.index("transcription.done")
    deltas = types_seen[1:done_index]
    if not deltas or any(t != "transcription.delta" for t in deltas):
        raise Defect("missing-completion-event", f"no delta events before done: {types_seen}")
    if any(t == "transcription.delta" for t in types_seen[done_index + 1:]):
        raise Defect("missing-completion-event", "delta event after transcription.done")
    done = websocket.sent[done_index]
    expected_text = "".join(e["delta"] for e in websocket.sent[1:done_index])
    if done["text"] != expected_text or not expected_text:
        raise Defect("missing-completion-event", f"done text {done['text']!r} != deltas {expected_text!r}")
    if connection.generation_task is None or not connection.generation_task.done():
        raise Defect("cleanup-does-not-await-generation", "generation task still pending after teardown")


async def scenario_connection_empty_final_commit(path):
    def done_seen(ws):
        return "transcription.done" in event_types(ws)

    connection, websocket = await run_connection(path, [SESSION_UPDATE, COMMIT_FINAL], done_seen)
    types_seen = event_types(websocket)
    if types_seen != ["session.created", "transcription.done"]:
        raise Defect(
            "missing-completion-event",
            f"empty final commit produced {types_seen}; want session.created + transcription.done",
        )
    if websocket.sent[1]["text"] != "":
        raise Defect("missing-completion-event", "empty audio must produce empty done text")


async def scenario_connection_commit_before_session(path):
    connection, websocket = await run_connection(path, [COMMIT_FINAL], lambda ws: len(ws.sent) >= 2)
    types_seen = event_types(websocket)
    if types_seen != ["session.created", "error"]:
        raise Defect("wrong-validation", f"commit before session.update produced {types_seen}")
    if websocket.sent[1].get("code") != "model_not_validated":
        raise Defect("wrong-validation", f"unexpected error event {websocket.sent[1]}")
    if connection.generation_task is not None:
        raise Defect("wrong-validation", "generation started without a validated session")


async def scenario_connection_peer_disconnect_mid_generation(path):
    def delta_seen(ws):
        return "transcription.delta" in event_types(ws)

    connection, websocket = await run_connection(
        path, [SESSION_UPDATE, append_event(), COMMIT], delta_seen
    )
    # The peer disconnected while generation was waiting for more audio: the
    # teardown must not return before the generation task has finished.
    require_generation_cleanup(
        connection, "cleanup returned while the generation task was still running"
    )


async def scenario_connection_cancel_connection_mid_generation(path):
    connection, websocket = new_connection(path, [SESSION_UPDATE, append_event(), COMMIT])
    task = asyncio.ensure_future(connection.handle_connection())
    deadline = asyncio.get_event_loop().time() + 1.0
    while "transcription.delta" not in event_types(websocket):
        if asyncio.get_event_loop().time() > deadline:
            raise Defect("missing-completion-event", "generation never started for non-final commit")
        await asyncio.sleep(0.01)
    task.cancel()
    try:
        await task
        raise Defect("cancel-ignored", "handle_connection ignored cancellation")
    except asyncio.CancelledError:
        pass
    require_generation_cleanup(
        connection, "cancelled connection left the generation task detached"
    )


# --- driver ------------------------------------------------------------------

CONNECTION_SCENARIOS = {
    "connection/final-commit-only": scenario_connection_final_commit_only,
    "connection/empty-final-commit": scenario_connection_empty_final_commit,
    "connection/commit-before-session": scenario_connection_commit_before_session,
    "connection/peer-disconnect-mid-generation": scenario_connection_peer_disconnect_mid_generation,
    "connection/cancel-connection-mid-generation": scenario_connection_cancel_connection_mid_generation,
}



def run_scenarios(groups):
    defects = 0
    for scenarios in groups:
        for name, scenario in scenarios.items():
            try:
                asyncio.run(asyncio.wait_for(scenario(CURRENT_SOURCE), SCENARIO_TIMEOUT_S))
            except Defect as defect:
                defects += 1
                print(f"DEFECT {name} {defect.defect_id}: {defect}")
            except Exception as error:
                defects += 1
                print(f"DEFECT {name} harness-error: {type(error).__name__}: {error}")
            else:
                print(f"OK {name}")
    return defects


CURRENT_SOURCE = ""
REQUIRE_ENGINE_ABORT = False


def main():
    global CURRENT_SOURCE, REQUIRE_ENGINE_ABORT
    parser = argparse.ArgumentParser()
    parser.add_argument("mode", choices=["buffer", "connection", "stream", "all", "patch"])
    parser.add_argument("path", help="fixture source file, or patch script for mode=patch")
    parser.add_argument("root", nargs="?", help="source tree to patch (mode=patch)")
    parser.add_argument("--require-engine-abort", action="store_true",
                        help="verify v0.34.0 aborts the active engine request on teardown")
    args = parser.parse_args()
    REQUIRE_ENGINE_ABORT = args.require_engine_abort

    if args.mode == "patch":
        spec = importlib.util.spec_from_file_location("voxtral_realtime_patch", args.path)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        try:
            module.patch_root(args.root)
        except Exception as error:
            print(f"DEFECT patch patcher-rejected: {type(error).__name__}: {error}")
            return 1
        print("OK patch")
        return 0

    CURRENT_SOURCE = args.path
    groups = []
    if args.mode in ("buffer", "all"):
        groups.append(BUFFER_SCENARIOS)
    if args.mode in ("connection", "all"):
        groups.append(CONNECTION_SCENARIOS)
    if args.mode in ("stream", "all"):
        groups.append(STREAM_SCENARIOS)
    return 1 if run_scenarios(groups) else 0


if __name__ == "__main__":
    sys.exit(main())
