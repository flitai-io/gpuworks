package main

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
)

const (
	omniInputRate       = 16000
	omniOutputRate      = 24000
	omniUnitSamples     = omniInputRate // 1.0 second per full-duplex TDM unit
	minWAVSampleRate    = 4000
	maxWAVSampleRate    = 384000
	maxWAVChannels      = 16
	maxWAVOutputSamples = omniInputRate * 600 // 10 minutes max per audio clip
)

// pcm16ToFloat32 decodes little-endian signed 16-bit PCM into [-1, 1] float32 samples.
func pcm16ToFloat32(pcm []byte) []float32 {
	n := len(pcm) / 2
	if n == 0 {
		return nil
	}
	out := make([]float32, n)
	for i := range n {
		v := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		out[i] = float32(v) / 32768.0
	}
	return out
}

// float32ToPCM16 encodes [-1, 1] float32 samples into little-endian signed 16-bit PCM.
func float32ToPCM16(samples []float32) []byte {
	if len(samples) == 0 {
		return nil
	}
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
			s = 0
		}
		if s > 1.0 {
			s = 1.0
		} else if s < -1.0 {
			s = -1.0
		}
		v := int32(math.Round(float64(s) * 32767.0))
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(int16(v)))
	}
	return out
}

// resampleLinear resamples mono float32 audio from srcRate to dstRate using linear interpolation.
func resampleLinear(in []float32, srcRate, dstRate int) []float32 {
	if len(in) == 0 || srcRate <= 0 || dstRate <= 0 {
		return nil
	}
	if srcRate == dstRate {
		cp := make([]float32, len(in))
		copy(cp, in)
		return cp
	}
	nOut := int(math.Round(float64(len(in)) * float64(dstRate) / float64(srcRate)))
	if nOut < 1 {
		nOut = 1
	}
	out := make([]float32, nOut)
	if len(in) == 1 {
		for i := range out {
			out[i] = in[0]
		}
		return out
	}
	ratio := float64(srcRate) / float64(dstRate)
	last := len(in) - 1
	for i := range nOut {
		pos := float64(i) * ratio
		lo := int(pos)
		if lo >= last {
			out[i] = in[last]
			continue
		}
		frac := float32(pos - float64(lo))
		out[i] = in[lo]*(1-frac) + in[lo+1]*frac
	}
	return out
}

func float32ToBase64(samples []float32) string {
	if len(samples) == 0 {
		return ""
	}
	raw := make([]byte, len(samples)*4)
	for i, s := range samples {
		binary.LittleEndian.PutUint32(raw[i*4:i*4+4], math.Float32bits(s))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func base64ToFloat32(b64 string) ([]float32, error) {
	if b64 == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	n := len(raw) / 4
	out := make([]float32, n)
	for i := range n {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4 : i*4+4]))
	}
	return out, nil
}

// wavToFloat32Mono16k parses a RIFF/WAVE PCM16 or IEEE float32 container into 16 kHz mono float32.
func wavToFloat32Mono16k(wav []byte) ([]float32, error) {
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, fmt.Errorf("unsupported audio container: expected RIFF/WAVE")
	}
	var (
		audioFormat   uint16
		channels      uint16
		sampleRate    uint32
		bitsPerSample uint16
		dataChunk     []byte
	)
	off := 12
	for off+8 <= len(wav) {
		id := string(wav[off : off+4])
		size := int(binary.LittleEndian.Uint32(wav[off+4 : off+8]))
		off += 8
		if size < 0 || off+size > len(wav) {
			size = len(wav) - off
		}
		chunk := wav[off : off+size]
		switch id {
		case "fmt ":
			if len(chunk) >= 16 {
				audioFormat = binary.LittleEndian.Uint16(chunk[0:2])
				channels = binary.LittleEndian.Uint16(chunk[2:4])
				sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
				bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			}
		case "data":
			dataChunk = chunk
		}
		off += size
		if size%2 == 1 {
			off++
		}
	}
	if channels == 0 || channels > maxWAVChannels || sampleRate < minWAVSampleRate || sampleRate > maxWAVSampleRate || len(dataChunk) == 0 {
		return nil, fmt.Errorf("invalid WAV parameters: channels=%d sample_rate=%d data_bytes=%d", channels, sampleRate, len(dataChunk))
	}
	ch := int(channels)
	var bytesPerSample int
	switch {
	case audioFormat == 1 && bitsPerSample == 16:
		bytesPerSample = 2
	case audioFormat == 3 && bitsPerSample == 32:
		bytesPerSample = 4
	default:
		return nil, fmt.Errorf("unsupported WAV format=%d bits=%d", audioFormat, bitsPerSample)
	}
	frames := len(dataChunk) / (bytesPerSample * ch)
	if frames <= 0 {
		return nil, fmt.Errorf("empty WAV audio data")
	}
	estOut := float64(frames) * float64(omniInputRate) / float64(sampleRate)
	if estOut > maxWAVOutputSamples {
		return nil, fmt.Errorf("WAV audio exceeds maximum duration (%d samples at %d Hz)", maxWAVOutputSamples, omniInputRate)
	}

	mono := make([]float32, frames)
	if audioFormat == 1 {
		for i := range frames {
			var acc float32
			for c := range ch {
				p := (i*ch + c) * 2
				acc += float32(int16(binary.LittleEndian.Uint16(dataChunk[p:p+2]))) / 32768.0
			}
			mono[i] = acc / float32(ch)
		}
	} else {
		for i := range frames {
			var acc float32
			for c := range ch {
				p := (i*ch + c) * 4
				v := math.Float32frombits(binary.LittleEndian.Uint32(dataChunk[p : p+4]))
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					v = 0
				} else if v > 1.0 {
					v = 1.0
				} else if v < -1.0 {
					v = -1.0
				}
				acc += v
			}
			mono[i] = acc / float32(ch)
		}
	}
	return resampleLinear(mono, int(sampleRate), omniInputRate), nil
}
