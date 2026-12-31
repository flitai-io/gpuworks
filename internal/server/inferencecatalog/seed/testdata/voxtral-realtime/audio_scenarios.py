"""Voxtral buffer and stream scenarios, with shared fixture helpers."""

import ast
import asyncio
import struct
import textwrap
import types
from collections.abc import AsyncGenerator, Iterable, Iterator
from pathlib import Path

_LOGGER = types.SimpleNamespace(
    debug=lambda *a, **k: None,
    info=lambda *a, **k: None,
    warning=lambda *a, **k: None,
    error=lambda *a, **k: None,
    exception=lambda *a, **k: None,
)


SCENARIO_TIMEOUT_S = 10.0

# Bounded audio configuration mirroring the upstream formulas: 80 ms streaming
# steps of 1280 samples at 16 kHz, 16 ms (256 samples) of look-ahead/look-back
# overlap per frame and 320 samples per audio token.
SAMPLING_RATE = 16000
FRAME_RATE = 12.5
LOOK_AHEAD_MS = 16.0
LOOK_BACK_MS = 16.0
RAW_AUDIO_PER_TOKEN = 320
PROMPT_TOKENS = [101, 102]

FRAME0_SIZE = 896   # 640 initial + 256 look-ahead
FRAME_SIZE = 1792   # 256 look-back + 1280 step + 256 look-ahead
STRIDE0 = 384       # FRAME0_SIZE - look-ahead - look-back

LEFT_PAD_SAMPLES = 128
RIGHT_PAD_SAMPLES = 640

AUDIO_CONFIG = types.SimpleNamespace(
    sampling_rate=SAMPLING_RATE,
    frame_rate=FRAME_RATE,
    streaming_look_ahead_ms=LOOK_AHEAD_MS,
    streaming_look_back_ms=LOOK_BACK_MS,
    raw_audio_length_per_tok=RAW_AUDIO_PER_TOKEN,
)


class Defect(Exception):
    def __init__(self, defect_id, detail):
        super().__init__(detail)
        self.defect_id = defect_id


# --- numpy stand-in -------------------------------------------------------
# Only the 1-D operations the fixtures use are mirrored: len, slicing,
# concatenate, zeros, frombuffer(int16).astype(float32)/32768.0 and .dtype.


class _NDArray:
    __slots__ = ("values", "dtype")

    def __init__(self, values, dtype):
        self.values = list(values)
        self.dtype = dtype

    def __len__(self):
        return len(self.values)

    def __getitem__(self, key):
        if isinstance(key, slice):
            return _NDArray(self.values[key], self.dtype)
        return self.values[key]

    def astype(self, dtype):
        return _NDArray([float(v) for v in self.values], dtype)

    def __truediv__(self, scalar):
        return _NDArray([v / scalar for v in self.values], self.dtype)


class _NPShim:
    ndarray = _NDArray
    int16 = "int16"
    float32 = "float32"

    @staticmethod
    def concatenate(arrays):
        values = []
        for array in arrays:
            values.extend(array.values)
        return _NDArray(values, arrays[0].dtype)

    @staticmethod
    def zeros(count, dtype):
        return _NDArray([0.0] * int(count), dtype)

    @staticmethod
    def frombuffer(buffer, dtype):
        count = len(buffer) // 2
        return _NDArray(struct.unpack("<%dh" % count, buffer[: count * 2]), dtype)


def samples(values):
    return _NDArray(values, "float32")


def ramp(count, start=0.0, step=0.001):
    return _NDArray([start + step * i for i in range(count)], "float32")


# --- asyncio gather spy ----------------------------------------------------
# The model-side lifecycle defect is a fire-and-forget cancel() of the feeder
# tasks: teardown must also await them. The feeder tasks are locals of
# buffer_realtime_audio, so recording gather calls is how the stream scenarios
# observe that. The connection scenarios do not use it: they check the
# generation task's state when cleanup returns (see run_connection).


class _AsyncioSpy:
    def __init__(self):
        self.gather_calls = []

    def __getattr__(self, name):
        return getattr(asyncio, name)

    def gather(self, *args, **kwargs):
        self.gather_calls.append(args)
        return asyncio.gather(*args, **kwargs)


# --- source loading --------------------------------------------------------


def load_class(path, class_name, namespace):
    text = Path(path).read_text(encoding="utf-8")
    tree = ast.parse(text)
    node = next(
        n for n in tree.body if isinstance(n, ast.ClassDef) and n.name == class_name
    )
    segment = ast.get_source_segment(text, node)
    exec(compile(segment, path, "exec"), namespace)
    return namespace[class_name]


def load_method(path, class_name, method_name, namespace):
    text = Path(path).read_text(encoding="utf-8")
    tree = ast.parse(text)
    cls = next(
        n for n in tree.body if isinstance(n, ast.ClassDef) and n.name == class_name
    )
    fn = next(
        n
        for n in cls.body
        if isinstance(n, ast.AsyncFunctionDef) and n.name == method_name
    )
    segment = textwrap.dedent(ast.get_source_segment(text, fn))
    lines = [line for line in segment.splitlines() if not line.strip().startswith("@")]
    exec(compile("\n".join(lines), path, "exec"), namespace)
    return namespace[method_name]


# --- shared stub types ------------------------------------------------------


class _TokensPrompt:
    def __init__(self, prompt_token_ids=None, multi_modal_data=None):
        self.prompt_token_ids = prompt_token_ids
        self.multi_modal_data = multi_modal_data


class _StreamingInput:
    def __init__(self, prompt):
        self.prompt = prompt


def frame_of(item):
    """Audio frame of one get_input_stream item. v0.23.0 and v0.30.0 wrap the
    prompt in a StreamingInput, v0.34.0 yields the TokensPrompt itself."""
    prompt = item.prompt if isinstance(item, _StreamingInput) else item
    return prompt.multi_modal_data["audio"][0]


# --- VoxtralRealtimeBuffer scenarios ----------------------------------------


def load_buffer_class(path):
    np = _NPShim()
    namespace = {
        "asyncio": asyncio,
        "np": np,
        "Iterator": Iterator,
        "AsyncGenerator": AsyncGenerator,
        "Iterable": Iterable,
        "AudioConfig": object,
        "StreamingInput": _StreamingInput,
        "TokensPrompt": _TokensPrompt,
        "logger": _LOGGER,
    }
    return load_class(path, "VoxtralRealtimeBuffer", namespace), np


async def collect_frames(path, chunks, cancel_after_frames=None):
    """Feed chunks (no implicit EOF when cancel_after_frames is set) and return
    the audio frame of every StreamingInput the buffer yields."""
    cls, np = load_buffer_class(path)
    buffer = cls(AUDIO_CONFIG, list(PROMPT_TOKENS))
    for chunk in chunks:
        await buffer.append_audio(chunk)
    stream = buffer.get_input_stream()
    frames = []
    if cancel_after_frames is None:
        await buffer.append_audio(None)
        async for item in stream:
            frames.append(frame_of(item))
            # Mirror the engine's token feedback: one streaming step's worth of
            # tokens per emitted frame, like feed_tokens does from the output.
            for token in range(4):
                await buffer.append_tokens([2000 + token])
        return frames
    iterator = stream.__aiter__()
    for _ in range(cancel_after_frames):
        frames.append(frame_of(await iterator.__anext__()))
    pending = asyncio.ensure_future(iterator.__anext__())
    await asyncio.sleep(0.05)
    pending.cancel()
    try:
        await pending
        raise Defect("cancel-ignored", "buffer kept waiting after cancellation")
    except asyncio.CancelledError:
        pass
    await stream.aclose()
    return frames


async def scenario_buffer_empty(path):
    frames = await collect_frames(path, [])
    if frames:
        raise Defect("empty-buffer-emitted-frame", f"empty stream emitted {len(frames)} frames")


async def scenario_buffer_partial_frame_tail(path):
    audio = ramp(1200)
    frames = await collect_frames(path, [audio])
    if len(frames) != 2:
        raise Defect(
            "tail-frame-dropped",
            f"1200-sample stream without trailing silence produced {len(frames)} frames; "
            "the 304 samples past the first frame's overlap were never decoded",
        )
    final = frames[1]
    if len(final) != FRAME_SIZE:
        raise Defect("tail-frame-dropped", f"final frame has {len(final)} samples, want {FRAME_SIZE}")
    tail = 1200 - STRIDE0
    if final.values[:tail] != audio.values[STRIDE0:]:
        raise Defect("tail-frame-dropped", "final frame does not contain the undecoded tail audio")
    if any(v != 0.0 for v in final.values[tail:]):
        raise Defect("tail-frame-dropped", "final frame is not zero-padded with silence at EOF")


async def scenario_buffer_step_aligned_tail(path):
    audio = ramp(1920)
    frames = await collect_frames(path, [audio])
    if len(frames) != 2:
        raise Defect(
            "tail-frame-dropped",
            f"1920-sample stream produced {len(frames)} frames; samples [640,1920) were never decoded",
        )
    tail = 1920 - STRIDE0
    if frames[1].values[:tail] != audio.values[STRIDE0:]:
        raise Defect("tail-frame-dropped", "final frame does not contain the tail audio")


async def scenario_buffer_overlap_only_tail(path):
    audio = ramp(FRAME0_SIZE)
    frames = await collect_frames(path, [audio])
    if len(frames) != 1:
        raise Defect(
            "overlap-tail-duplicated",
            f"stream ending exactly at a frame boundary produced {len(frames)} frames; "
            "the overlap region must not be decoded twice",
        )
    if frames[0].values != audio.values:
        raise Defect("overlap-tail-duplicated", "single frame content mismatch")


async def scenario_buffer_multi_chunk_tail(path):
    audio = ramp(1200)
    chunks = [
        _NDArray(audio.values[:500], "float32"),
        _NDArray(audio.values[500:900], "float32"),
        _NDArray(audio.values[900:], "float32"),
    ]
    frames = await collect_frames(path, chunks)
    if len(frames) != 2:
        raise Defect(
            "tail-frame-dropped",
            f"3-chunk 1200-sample stream produced {len(frames)} frames",
        )
    tail = 1200 - STRIDE0
    if frames[1].values[:tail] != audio.values[STRIDE0:]:
        raise Defect("tail-frame-dropped", "final frame lost tail audio across chunk boundaries")


async def scenario_buffer_cancel_mid_frame(path):
    frames = await collect_frames(path, [ramp(1200)], cancel_after_frames=1)
    if len(frames) != 1:
        raise Defect("cancel-ignored", f"expected exactly one frame before cancel, got {len(frames)}")


# --- buffer_realtime_audio stream scenarios ---------------------------------


def stream_namespace(spy, buffer_cls):
    left_pad = types.SimpleNamespace(audio_array=_NDArray([0.0] * LEFT_PAD_SAMPLES, "float32"))
    right_pad = types.SimpleNamespace(audio_array=_NDArray([0.0] * RIGHT_PAD_SAMPLES, "float32"))
    audio_encoder = types.SimpleNamespace(
        audio_config=AUDIO_CONFIG,
        encode_streaming_tokens=lambda: [7],
        get_padding_audio=lambda: (left_pad, right_pad),
    )
    tokenizer = types.SimpleNamespace(
        instruct=types.SimpleNamespace(
            start=lambda: list(PROMPT_TOKENS),
            audio_encoder=audio_encoder,
        ),
    )
    return {
        "asyncio": spy,
        "np": _NPShim(),
        "cached_tokenizer_from_config": lambda model_config: tokenizer,
        "VoxtralRealtimeBuffer": buffer_cls,
        "VLLM_ENGINE_ITERATION_TIMEOUT_S": 1,
        "AsyncGenerator": AsyncGenerator,
        "Iterable": Iterable,
        "PromptType": object,
        "ModelConfig": object,
    }


# v0.34.0 reads max_model_len to stop a stream that outgrows the context;
# the value is the model's own (see the catalog entry's context_length).
MODEL_CONFIG = types.SimpleNamespace(max_model_len=131072)


async def finite_audio_stream(chunks):
    for chunk in chunks:
        yield chunk


async def hanging_audio_stream(chunks):
    for chunk in chunks:
        yield chunk
    await asyncio.Event().wait()


async def run_stream(path, chunks, hanging=False, cancel=False):
    spy = _AsyncioSpy()
    buffer_cls, np = load_buffer_class(path)
    namespace = stream_namespace(spy, buffer_cls)
    function = load_method(path, "VoxtralRealtimeGeneration", "buffer_realtime_audio", namespace)
    input_stream = asyncio.Queue()
    stream = hanging_audio_stream(chunks) if hanging else finite_audio_stream(chunks)
    prompts = []

    async def consume():
        async for prompt in function(None, stream, input_stream, MODEL_CONFIG):
            prompts.append(prompt)
            for _ in range(4):
                input_stream.put_nowait([999])
        return len(prompts)

    task = asyncio.ensure_future(consume())
    if cancel:
        await asyncio.sleep(0.1)
        task.cancel()
        try:
            await task
            raise Defect("cancel-ignored", "stream consumer ignored cancellation")
        except asyncio.CancelledError:
            pass
    else:
        await asyncio.wait_for(task, SCENARIO_TIMEOUT_S)
    return prompts, spy


async def scenario_stream_flush_tail(path):
    prompts, spy = await run_stream(path, [ramp(1200)])
    if len(prompts) != 2:
        raise Defect(
            "tail-frame-dropped",
            f"model-side stream yielded {len(prompts)} prompts; the final partial frame was dropped",
        )
    if not spy.gather_calls:
        raise Defect("cleanup-does-not-await-tasks", "stream teardown never gathered its feeder tasks")


async def scenario_stream_empty_commit(path):
    prompts, spy = await run_stream(path, [])
    if len(prompts) != 1:
        raise Defect(
            "missing-final-frame",
            f"empty stream yielded {len(prompts)} prompts; the right-padding frame must still be emitted",
        )
    if not spy.gather_calls:
        raise Defect("cleanup-does-not-await-tasks", "stream teardown never gathered its feeder tasks")


async def scenario_stream_cancel_mid_frame(path):
    prompts, spy = await run_stream(path, [ramp(500)], hanging=True, cancel=True)
    if prompts:
        raise Defect("cancel-ignored", f"cancelled stream yielded {len(prompts)} prompts")
    if not spy.gather_calls:
        raise Defect(
            "cleanup-does-not-await-tasks",
            "cancelled stream left audio/token feeder tasks detached",
        )


BUFFER_SCENARIOS = {
    "buffer/empty-buffer": scenario_buffer_empty,
    "buffer/partial-frame-tail": scenario_buffer_partial_frame_tail,
    "buffer/step-aligned-tail": scenario_buffer_step_aligned_tail,
    "buffer/overlap-only-tail": scenario_buffer_overlap_only_tail,
    "buffer/multi-chunk-tail": scenario_buffer_multi_chunk_tail,
    "buffer/cancel-mid-frame": scenario_buffer_cancel_mid_frame,
}

STREAM_SCENARIOS = {
    "stream/stream-flush-tail": scenario_stream_flush_tail,
    "stream/stream-empty-commit": scenario_stream_empty_commit,
    "stream/stream-cancel-mid-frame": scenario_stream_cancel_mid_frame,
}
