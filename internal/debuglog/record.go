package debuglog

import "io"

// RequestCaptureBytes bounds a single recorded exchange across all its events.
const RequestCaptureBytes int64 = 16 << 20

// WriteRecord lets each sink check a whole JSONL event against its remaining
// budget before streaming it.
func WriteRecord(dst io.Writer, src io.ReaderAt, size int64) (int64, error) {
	if w, ok := dst.(interface {
		WriteRecord(io.ReaderAt, int64) (int64, error)
	}); ok {
		return w.WriteRecord(src, size)
	}
	return io.CopyN(dst, io.NewSectionReader(src, 0, size), size)
}
