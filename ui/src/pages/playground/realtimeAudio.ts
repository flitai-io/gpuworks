export const REALTIME_SAMPLE_RATE = 24000;
export const REALTIME_CHUNK_BYTES = REALTIME_SAMPLE_RATE * 2 * 0.25; // 250 ms @ 24 kHz mono PCM16

export interface DecodedWav {
  pcm16: Uint8Array;
  durationSec: number;
  sourceRate: number;
  channels: number;
}

export function resampleLinear(input: Float32Array, fromRate: number, toRate: number): Float32Array {
  if (!input.length || fromRate <= 0 || toRate <= 0) return new Float32Array(0);
  if (fromRate === toRate) return input;
  const ratio = fromRate / toRate;
  const outLength = Math.max(1, Math.floor(input.length / ratio));
  const out = new Float32Array(outLength);
  for (let i = 0; i < outLength; i++) {
    const pos = i * ratio;
    const i0 = Math.floor(pos);
    const i1 = Math.min(i0 + 1, input.length - 1);
    const frac = pos - i0;
    out[i] = input[i0] + (input[i1] - input[i0]) * frac;
  }
  return out;
}

export function float32ToPcm16(samples: Float32Array): Uint8Array {
  const bytes = new Uint8Array(samples.length * 2);
  const view = new DataView(bytes.buffer);
  for (let i = 0; i < samples.length; i++) {
    const clamped = Math.max(-1, Math.min(1, samples[i]));
    const int16 = clamped < 0 ? Math.round(clamped * 32768) : Math.round(clamped * 32767);
    view.setInt16(i * 2, int16, true);
  }
  return bytes;
}

export function bytesToBase64(bytes: Uint8Array): string {
  let binary = "";
  const step = 0x8000;
  for (let i = 0; i < bytes.length; i += step) {
    binary += String.fromCharCode(...bytes.subarray(i, i + step));
  }
  return btoa(binary);
}

export function pcm16Base64ToFloat32(base64: string): Float32Array {
  if (!base64) return new Float32Array(0);
  const binary = atob(base64);
  const sampleCount = Math.floor(binary.length / 2);
  const out = new Float32Array(sampleCount);
  for (let i = 0; i < sampleCount; i++) {
    const lo = binary.charCodeAt(i * 2);
    const hi = binary.charCodeAt(i * 2 + 1);
    let val = lo | (hi << 8);
    if (val >= 0x8000) val -= 0x10000;
    out[i] = val / 32768;
  }
  return out;
}

export function computeRms(samples: Float32Array): number {
  if (!samples.length) return 0;
  let sum = 0;
  for (let i = 0; i < samples.length; i++) sum += samples[i] * samples[i];
  return Math.sqrt(sum / samples.length);
}

export function chunkPcm16Base64(pcm16: Uint8Array, chunkBytes = REALTIME_CHUNK_BYTES): string[] {
  const step = Math.max(2, chunkBytes - (chunkBytes % 2));
  const chunks: string[] = [];
  for (let offset = 0; offset < pcm16.length; offset += step) {
    chunks.push(bytesToBase64(pcm16.subarray(offset, offset + step)));
  }
  return chunks;
}

function asciiAt(view: DataView, offset: number, length: number): string {
  let out = "";
  for (let i = 0; i < length; i++) out += String.fromCharCode(view.getUint8(offset + i));
  return out;
}

// Pure RIFF/WAVE decoder supporting PCM (8/16/24/32-bit) and IEEE float (32-bit),
// downmixed to mono and resampled to targetRate PCM16.
export function decodeWavToPcm16(buffer: ArrayBuffer, targetRate = REALTIME_SAMPLE_RATE): DecodedWav {
  if (buffer.byteLength < 44) throw new Error("WAV file is too short");
  const view = new DataView(buffer);
  if (asciiAt(view, 0, 4) !== "RIFF" || asciiAt(view, 8, 4) !== "WAVE") {
    throw new Error("Unsupported format: expected RIFF/WAVE");
  }
  let audioFormat = 0;
  let channels = 0;
  let sourceRate = 0;
  let bitsPerSample = 0;
  let dataOffset = -1;
  let dataSize = 0;

  let offset = 12;
  while (offset + 8 <= view.byteLength) {
    const chunkID = asciiAt(view, offset, 4);
    const chunkSize = view.getUint32(offset + 4, true);
    const bodyStart = offset + 8;
    if (chunkID === "fmt " && chunkSize >= 16 && bodyStart + 16 <= view.byteLength) {
      audioFormat = view.getUint16(bodyStart, true);
      channels = view.getUint16(bodyStart + 2, true);
      sourceRate = view.getUint32(bodyStart + 4, true);
      bitsPerSample = view.getUint16(bodyStart + 14, true);
    } else if (chunkID === "data") {
      dataOffset = bodyStart;
      dataSize = Math.min(chunkSize, view.byteLength - bodyStart);
      break;
    }
    offset = bodyStart + chunkSize + (chunkSize % 2);
  }

  if (dataOffset < 0 || !channels || !sourceRate || !bitsPerSample) {
    throw new Error("WAV header is missing fmt or data chunk");
  }
  if (audioFormat !== 1 && audioFormat !== 3) {
    throw new Error(`Unsupported WAV audio format (${audioFormat}); expected PCM or IEEE float`);
  }
  const bytesPerSample = bitsPerSample / 8;
  const frameStride = bytesPerSample * channels;
  if (!Number.isInteger(bytesPerSample) || frameStride <= 0) {
    throw new Error(`Unsupported WAV bit depth (${bitsPerSample})`);
  }
  const frameCount = Math.floor(dataSize / frameStride);
  const mono = new Float32Array(frameCount);

  for (let i = 0; i < frameCount; i++) {
    let acc = 0;
    for (let ch = 0; ch < channels; ch++) {
      const pos = dataOffset + i * frameStride + ch * bytesPerSample;
      let sample = 0;
      if (audioFormat === 3 && bitsPerSample === 32) {
        sample = view.getFloat32(pos, true);
      } else if (bitsPerSample === 8) {
        sample = (view.getUint8(pos) - 128) / 128;
      } else if (bitsPerSample === 16) {
        sample = view.getInt16(pos, true) / 32768;
      } else if (bitsPerSample === 24) {
        let v = view.getUint8(pos) | (view.getUint8(pos + 1) << 8) | (view.getUint8(pos + 2) << 16);
        if (v & 0x800000) v |= ~0xffffff;
        sample = v / 8388608;
      } else if (bitsPerSample === 32) {
        sample = view.getInt32(pos, true) / 2147483648;
      } else {
        throw new Error(`Unsupported WAV bit depth (${bitsPerSample})`);
      }
      acc += sample;
    }
    mono[i] = acc / channels;
  }

  const resampled = resampleLinear(mono, sourceRate, targetRate);
  const pcm16 = float32ToPcm16(resampled);
  return {
    pcm16,
    durationSec: resampled.length / targetRate,
    sourceRate,
    channels,
  };
}

type AudioContextCtor = typeof AudioContext;

function audioContextCtor(): AudioContextCtor | undefined {
  const win = window as unknown as { AudioContext?: AudioContextCtor; webkitAudioContext?: AudioContextCtor };
  return win.AudioContext || win.webkitAudioContext;
}

export class RealtimeAudioPlayer {
  private ctx: AudioContext | undefined;
  private nextTime = 0;
  private active = new Set<AudioBufferSourceNode>();
  private onSpeakingChange?: (speaking: boolean) => void;

  constructor(onSpeakingChange?: (speaking: boolean) => void) {
    this.onSpeakingChange = onSpeakingChange;
  }

  get isPlaying(): boolean {
    return this.active.size > 0;
  }

  async prepare(): Promise<void> {
    const Ctor = audioContextCtor();
    if (!Ctor) return;
    if (!this.ctx) this.ctx = new Ctor({ sampleRate: REALTIME_SAMPLE_RATE });
    if (this.ctx.state === "suspended") await this.ctx.resume();
  }

  enqueue(pcm16Base64: string): number {
    const samples = pcm16Base64ToFloat32(pcm16Base64);
    if (!samples.length) return 0;
    const duration = samples.length / REALTIME_SAMPLE_RATE;
    const Ctor = audioContextCtor();
    if (!Ctor) return duration;
    if (!this.ctx) this.ctx = new Ctor({ sampleRate: REALTIME_SAMPLE_RATE });
    if (this.ctx.state === "suspended") void this.ctx.resume();

    const buffer = this.ctx.createBuffer(1, samples.length, REALTIME_SAMPLE_RATE);
    buffer.getChannelData(0).set(samples);
    const source = this.ctx.createBufferSource();
    source.buffer = buffer;
    source.connect(this.ctx.destination);

    const now = this.ctx.currentTime;
    if (this.nextTime < now + 0.02) this.nextTime = now + 0.04;
    source.start(this.nextTime);
    this.nextTime += buffer.duration;

    const wasPlaying = this.active.size > 0;
    this.active.add(source);
    if (!wasPlaying) this.onSpeakingChange?.(true);
    source.onended = () => {
      this.active.delete(source);
      if (this.active.size === 0) this.onSpeakingChange?.(false);
    };
    return duration;
  }

  interrupt(): void {
    for (const source of this.active) {
      try { source.stop(); } catch { /* already ended */ }
    }
    this.active.clear();
    if (this.ctx) this.nextTime = this.ctx.currentTime;
    this.onSpeakingChange?.(false);
  }

  close(): void {
    this.interrupt();
    if (this.ctx) {
      void this.ctx.close().catch(() => {});
      this.ctx = undefined;
    }
  }
}

export interface MicCaptureCallbacks {
  onChunk: (pcm16Base64: string) => void;
  onLevel: (rms: number) => void;
}

export class RealtimeMicCapture {
  private stream: MediaStream | undefined;
  private ctx: AudioContext | undefined;
  private source: MediaStreamAudioSourceNode | undefined;
  private processor: ScriptProcessorNode | undefined;
  private mute: GainNode | undefined;

  async start(callbacks: MicCaptureCallbacks): Promise<void> {
    this.stop();
    const Ctor = audioContextCtor();
    if (!Ctor || !navigator.mediaDevices?.getUserMedia) {
      throw new Error("WebAudio microphone capture is not supported in this browser");
    }
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
        channelCount: 1,
      },
    });
    const ctx = new Ctor();
    if (ctx.state === "suspended") await ctx.resume();
    const source = ctx.createMediaStreamSource(stream);
    const processor = ctx.createScriptProcessor(4096, 1, 1);
    const mute = ctx.createGain();
    mute.gain.value = 0;

    let pending: Uint8Array[] = [];
    let pendingBytes = 0;
    processor.onaudioprocess = (event) => {
      const channel = event.inputBuffer.getChannelData(0);
      callbacks.onLevel(computeRms(channel));
      const resampled = resampleLinear(channel, ctx.sampleRate, REALTIME_SAMPLE_RATE);
      const pcm = float32ToPcm16(resampled);
      pending.push(pcm);
      pendingBytes += pcm.length;
      if (pendingBytes >= REALTIME_CHUNK_BYTES) {
        const merged = new Uint8Array(pendingBytes);
        let offset = 0;
        for (const piece of pending) {
          merged.set(piece, offset);
          offset += piece.length;
        }
        pending = [];
        pendingBytes = 0;
        callbacks.onChunk(bytesToBase64(merged));
      }
    };

    source.connect(processor);
    processor.connect(mute);
    mute.connect(ctx.destination);

    this.stream = stream;
    this.ctx = ctx;
    this.source = source;
    this.processor = processor;
    this.mute = mute;
  }

  stop(): void {
    try { this.processor?.disconnect(); } catch { /* ignore */ }
    try { this.source?.disconnect(); } catch { /* ignore */ }
    try { this.mute?.disconnect(); } catch { /* ignore */ }
    this.stream?.getTracks().forEach((track) => track.stop());
    if (this.ctx) void this.ctx.close().catch(() => {});
    this.processor = undefined;
    this.source = undefined;
    this.mute = undefined;
    this.stream = undefined;
    this.ctx = undefined;
  }
}
