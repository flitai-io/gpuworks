package debuglog

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

func (r *Rolling) snapshot(ctx context.Context, from, to time.Time) ([]rollingFile, error) {
	if from.IsZero() || to.Before(from) {
		return nil, errors.New("invalid rolling DEBUG time window")
	}
	if err := r.flush(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.pruneLocked(r.now(), 0); err != nil {
		return nil, err
	}
	var out []rollingFile
	for _, f := range r.files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.legacyRequest || f.size == 0 || f.first.After(to) || (!f.last.IsZero() && f.last.Before(from)) {
			continue
		}
		out = append(out, rollingFile{name: f.name, size: f.size})
	}
	return out, nil
}

func (r *Rolling) visit(ctx context.Context, files []rollingFile, callback func(string, int64, io.Reader) error) error {
	for _, part := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(r.dir, part.name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		err = callback(part.name, part.size, io.LimitReader(f, part.size))
		_ = f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// WriteLogs streams records from the window, including both boundaries.
func (r *Rolling) WriteLogs(ctx context.Context, from, to time.Time, w io.Writer) error {
	files, err := r.snapshot(ctx, from, to)
	if err != nil {
		return err
	}
	return r.visit(ctx, files, func(_ string, _ int64, src io.Reader) error {
		return logLines(ctx, src, from, to, func(line []byte) error {
			_, err := w.Write(line)
			return err
		})
	})
}

// WriteRecentLogs keeps the newest complete records that fit max, written in
// chronological order. Only a boundary segment needs part of its lines skipped.
func (r *Rolling) WriteRecentLogs(ctx context.Context, from, to time.Time, w io.Writer, max int64) (bool, error) {
	if max < 0 {
		return false, errors.New("negative rolling DEBUG export size")
	}
	files, err := r.snapshot(ctx, from, to)
	if err != nil {
		return false, err
	}
	var size int64
	for _, f := range files {
		size += f.size
	}
	first := 0
	var skip int64
	if size > max {
		var matched int64
		for i := len(files) - 1; i >= 0; i-- {
			err := r.visit(ctx, files[i:i+1], func(_ string, _ int64, src io.Reader) error {
				return logLines(ctx, src, from, to, func(line []byte) error {
					matched += int64(len(line))
					return nil
				})
			})
			if err != nil {
				return false, err
			}
			if matched > max {
				first, skip = i, matched-max
				break
			}
		}
	}
	truncated := skip > 0
	err = r.visit(ctx, files[first:], func(name string, _ int64, src io.Reader) error {
		return logLines(ctx, src, from, to, func(line []byte) error {
			if skip > 0 && name == files[first].name {
				skip -= int64(len(line))
				return nil
			}
			_, err := w.Write(line)
			return err
		})
	})
	return truncated, err
}

func logTimestamp(line []byte) (time.Time, error) {
	field, _, _ := bytes.Cut(line, []byte(" "))
	return time.Parse(time.RFC3339Nano, string(bytes.TrimPrefix(field, []byte("time="))))
}

func logLines(ctx context.Context, src io.Reader, from, to time.Time, visit func([]byte) error) error {
	reader := bufio.NewReaderSize(src, maxDebugLine)
	oversized := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := reader.ReadSlice('\n')
		switch err {
		case io.EOF:
			return nil // Never turn an interrupted final write into a complete record.
		case bufio.ErrBufferFull:
			oversized = true
			continue
		case nil:
		default:
			return err
		}
		if oversized {
			oversized = false
			continue
		}
		ts, err := logTimestamp(line)
		if err != nil || ts.Before(from) || ts.After(to) {
			continue
		}
		if err := visit(line); err != nil {
			return err
		}
	}
}
