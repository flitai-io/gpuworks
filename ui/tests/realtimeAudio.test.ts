import assert from "node:assert/strict";
import test from "node:test";
import {
  bytesToBase64,
  chunkPcm16Base64,
  computeRms,
  decodeWavToPcm16,
  float32ToPcm16,
  pcm16Base64ToFloat32,
  REALTIME_SAMPLE_RATE,
  resampleLinear,
} from "../src/pages/playground/realtimeAudio.ts";

function buildPcm16Wav(samples: number[], sampleRate: number, channels = 1): ArrayBuffer {
  const dataBytes = samples.length * 2;
  const buf = new ArrayBuffer(44 + dataBytes);
  const view = new DataView(buf);
  const writeStr = (off: number, s: string) => {
    for (let i = 0; i < s.length; i++) view.setUint8(off + i, s.charCodeAt(i));
  };
  writeStr(0, "RIFF");
  view.setUint32(4, 36 + dataBytes, true);
  writeStr(8, "WAVE");
  writeStr(12, "fmt ");
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true); // PCM
  view.setUint16(22, channels, true);
  view.setUint32(24, sampleRate, true);
  view.setUint32(28, sampleRate * channels * 2, true);
  view.setUint16(32, channels * 2, true);
  view.setUint16(34, 16, true);
  writeStr(36, "data");
  view.setUint32(40, dataBytes, true);
  for (let i = 0; i < samples.length; i++) {
    view.setInt16(44 + i * 2, samples[i], true);
  }
  return buf;
}

test("float32ToPcm16 and pcm16Base64ToFloat32 round-trip within 16-bit quantization", () => {
  const input = new Float32Array([-1, -0.5, 0, 0.25, 0.5, 1]);
  const pcm = float32ToPcm16(input);
  const restored = pcm16Base64ToFloat32(bytesToBase64(pcm));
  assert.equal(restored.length, input.length);
  for (let i = 0; i < input.length; i++) {
    assert.ok(Math.abs(restored[i] - input[i]) < 0.001, `index ${i}: ${restored[i]} vs ${input[i]}`);
  }
});

test("resampleLinear scales sample counts accurately and computeRms returns expected amplitude", () => {
  const sine48k = new Float32Array(4800);
  for (let i = 0; i < sine48k.length; i++) sine48k[i] = 0.5 * Math.sin((2 * Math.PI * 440 * i) / 48000);
  const down24k = resampleLinear(sine48k, 48000, 24000);
  assert.equal(down24k.length, 2400);
  const rms = computeRms(down24k);
  assert.ok(rms > 0.34 && rms < 0.37, `unexpected RMS ${rms}`);
});

test("decodeWavToPcm16 downmixes stereo 16 kHz WAV and resamples to 24 kHz mono PCM16", () => {
  const frames = 1600; // 0.1 s @ 16 kHz
  const interleaved: number[] = [];
  for (let i = 0; i < frames; i++) {
    interleaved.push(16384, 0); // L=0.5, R=0 -> mono=0.25
  }
  const decoded = decodeWavToPcm16(buildPcm16Wav(interleaved, 16000, 2), REALTIME_SAMPLE_RATE);
  assert.equal(decoded.channels, 2);
  assert.equal(decoded.sourceRate, 16000);
  assert.ok(Math.abs(decoded.durationSec - 0.1) < 0.005);
  assert.equal(decoded.pcm16.byteLength, 2400 * 2);

  const chunks = chunkPcm16Base64(decoded.pcm16, 1600);
  assert.equal(chunks.length, 3);
  const firstFloat = pcm16Base64ToFloat32(chunks[0]);
  assert.ok(Math.abs(firstFloat[10] - 0.25) < 0.01);
});

test("decodeWavToPcm16 rejects non-WAV buffers", () => {
  const junk = new Uint8Array(64).buffer;
  assert.throws(() => decodeWavToPcm16(junk), /RIFF\/WAVE/);
});
