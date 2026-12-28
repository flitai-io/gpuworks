package legacyflate

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGzipWriterMatchesGo126GoldenVectors(t *testing.T) {
	var repeated bytes.Buffer
	for i := range 2000 {
		repeated.WriteString("models/org/model-")
		repeated.WriteByte(byte('a' + i%26))
		repeated.WriteString("/model.yaml: schema_version: 3, quantization: bf16\n")
	}
	var pseudoRandom [96 * 1024]byte
	var x uint64 = 0x9e3779b97f4a7c15
	for i := range pseudoRandom {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		pseudoRandom[i] = byte(x)
	}
	cases := []struct {
		name   string
		data   []byte
		sha256 string
		length int
	}{
		{
			name:   "empty",
			data:   nil,
			sha256: "30e6fa98fb48c2b132824d1ac5e2243c0be9e9082ff32598d34d7687ca7f6c7f",
			length: 23,
		},
		{
			name:   "short",
			data:   []byte("gpuworks catalog manifest\n"),
			sha256: "dee52e51e9fc410410d0449d572a533299bdd6c3cefb2034170d36701c068484",
			length: 50,
		},
		{
			name:   "repeated-multi-block",
			data:   repeated.Bytes(),
			sha256: "36657e2abfc95c76f43f31fb35cc855156b735e11c37a8c079635587b458468c",
			length: 908,
		},
		{
			name:   "incompressible-stored-blocks",
			data:   pseudoRandom[:],
			sha256: "75b8b8f1e5ee0f92f1e9a1f72ae7086bd9392b9095dc5fd1ba6c20da39cf31d5",
			length: 98357,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got bytes.Buffer
			w := NewGzipWriter(&got)
			for off := 0; off < len(tc.data); off += 4096 {
				end := min(off+4096, len(tc.data))
				if _, err := w.Write(tc.data[off:end]); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(got.Bytes())
			gotHex := hex.EncodeToString(sum[:])
			if gotHex != tc.sha256 || got.Len() != tc.length {
				t.Fatalf("got sha256=%s len=%d, want sha256=%s len=%d", gotHex, got.Len(), tc.sha256, tc.length)
			}
			if strings.HasPrefix(runtime.Version(), "go1.26.") {
				var want bytes.Buffer
				gz := gzip.NewWriter(&want)
				gz.Header.ModTime = time.Unix(0, 0).UTC()
				gz.Header.OS = 255
				if _, err := gz.Write(tc.data); err != nil {
					t.Fatal(err)
				}
				if err := gz.Close(); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got.Bytes(), want.Bytes()) {
					t.Fatalf("legacyflate output differed from Go 1.26 stdlib gzip (got %d bytes, want %d bytes)", got.Len(), want.Len())
				}
			}
		})
	}
}
