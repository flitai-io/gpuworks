package legacyflate

import (
	"encoding/binary"
	"hash/crc32"
	"io"
)

// NewGzipWriter returns an io.WriteCloser that emits the exact gzip byte
// stream Go 1.26's compress/gzip.NewWriter produced with ModTime=Unix(0,0)
// and OS=255 at DefaultCompression (level 6). It exists exclusively so newer
// Go toolchains can verify pre-existing Go 1.26 catalog package digests.
func NewGzipWriter(w io.Writer) io.WriteCloser {
	return &gzipWriter{w: w}
}

type gzipWriter struct {
	w           io.Writer
	wroteHeader bool
	closed      bool
	compressor  compressor
	digest      uint32
	size        uint32
	err         error
}

// canonicalGzipHeader matches compress/gzip.Writer with ModTime=Unix(0,0), OS=255, XFL=0.
var canonicalGzipHeader = [10]byte{0x1f, 0x8b, 0x08, 0, 0, 0, 0, 0, 0, 255}

func (z *gzipWriter) writeHeader() error {
	if z.wroteHeader {
		return nil
	}
	z.wroteHeader = true
	_, z.err = z.w.Write(canonicalGzipHeader[:])
	if z.err != nil {
		return z.err
	}
	z.compressor.initDefault(z.w)
	return nil
}

func (z *gzipWriter) Write(p []byte) (int, error) {
	if z.err != nil {
		return 0, z.err
	}
	if err := z.writeHeader(); err != nil {
		return 0, err
	}
	z.size += uint32(len(p))
	z.digest = crc32.Update(z.digest, crc32.IEEETable, p)
	n, err := z.compressor.write(p)
	if err != nil {
		z.err = err
	}
	return n, err
}

func (z *gzipWriter) Close() error {
	if z.err != nil {
		return z.err
	}
	if z.closed {
		return nil
	}
	z.closed = true
	if err := z.writeHeader(); err != nil {
		return err
	}
	if err := z.compressor.close(); err != nil {
		z.err = err
		return err
	}
	var trailer [8]byte
	binary.LittleEndian.PutUint32(trailer[0:4], z.digest)
	binary.LittleEndian.PutUint32(trailer[4:8], z.size)
	_, z.err = z.w.Write(trailer[:])
	return z.err
}
