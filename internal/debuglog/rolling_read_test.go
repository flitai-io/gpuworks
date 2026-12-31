package debuglog

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecentRollingExportFindsTheLatestWholeLinesAcrossSegmentsInTheWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	line := func(at time.Time, mark string) string {
		return fmt.Sprintf("time=%s level=DEBUG msg=%s\n", at.Format(time.RFC3339Nano), mark)
	}
	first, second, third, last := line(now.Add(-4*time.Minute), "one"), line(now.Add(-3*time.Minute), "two"), line(now.Add(-2*time.Minute), "three"), line(now.Add(-time.Minute), "four")
	for i, body := range []string{first + second, third, last + line(now, "outside")} {
		name := fmt.Sprintf("%019d.log.%d.log", now.Add(time.Duration(i-4)*time.Minute).UnixNano(), i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := NewRolling(dir, false, 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, tc := range []struct {
		max  int
		want string
		cut  bool
	}{
		{len(second + third + last), second + third + last, true},
		{len(second+third+last) - 1, third + last, true},
		{len(last) - 1, "", true},
		{0, "", true},
		{len(first + second + third + last), first + second + third + last, false},
		{100000, first + second + third + last, false},
	} {
		var out bytes.Buffer
		cut, err := r.WriteRecentLogs(t.Context(), now.Add(-4*time.Minute), now.Add(-time.Minute), &out, int64(tc.max))
		if err != nil || cut != tc.cut || out.String() != tc.want {
			t.Fatalf("max=%d: cut=%t bytes=%q err=%v", tc.max, cut, out.String(), err)
		}
	}
}

func TestRollingSnapshotUsesRecordTimesDespiteQueuedAndOutOfOrderWrites(t *testing.T) {
	now := time.Now().UTC()
	r, err := NewRolling(t.TempDir(), true, 12<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	from := now.Add(-2 * time.Minute)
	to := now.Add(-time.Minute)
	for _, ts := range []time.Time{from.Add(-time.Nanosecond), to, from, to.Add(time.Nanosecond)} {
		padding := 950
		if ts.Equal(from) || ts.Equal(to) {
			padding = 610
		}
		line := fmt.Sprintf("time=%s level=DEBUG msg=%0*d\n", ts.Format(time.RFC3339Nano), padding, 1)
		if _, err := (rollingOutput{r}).Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := r.snapshot(t.Context(), from, to)
	if err != nil || len(parts) != 1 {
		t.Fatalf("snapshot selected %d segments, want only the middle one: %v", len(parts), err)
	}
	var out bytes.Buffer
	if err := r.WriteLogs(t.Context(), from, to, &out); err != nil || bytes.Count(out.Bytes(), []byte("\n")) != 2 {
		t.Fatalf("lost a boundary record: %d bytes, %v", out.Len(), err)
	}
}

func TestRecentRollingExportContinuesAfterConcurrentEviction(t *testing.T) {
	now := time.Now().UTC()
	r, err := NewRolling(t.TempDir(), true, 12<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var lines []string
	for i := range 3 {
		line := fmt.Sprintf("time=%s level=DEBUG msg=%01000d\n", now.Format(time.RFC3339Nano), i)
		if _, err := (rollingOutput{r}).Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		_, err := r.WriteRecentLogs(t.Context(), now, now, writer, int64(len(lines[0])*3))
		done <- err
		writer.CloseWithError(err)
	}()
	// The writer holds the first file open and cannot advance to the second yet.
	var first [1]byte
	if _, err := io.ReadFull(reader, first[:]); err != nil {
		t.Fatal(err)
	}
	if err := r.Configure(true, time.Hour, 4096); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || string(first[:])+string(rest) != lines[0]+lines[2] {
		t.Fatalf("evicted segment interrupted export or changed retained records: %v, %d bytes", err, len(rest)+1)
	}
}

func TestRollingExportSkipsIncompleteAndOversizedRecords(t *testing.T) {
	now := time.Now()
	start := "time=" + now.Format(time.RFC3339Nano) + " level=DEBUG msg="
	complete := start + "after\n"
	body := start + strings.Repeat("x", 2*maxDebugLine) + "\n" + complete + start + "interrupted"
	var got bytes.Buffer
	err := logLines(t.Context(), strings.NewReader(body), now, now, func(line []byte) error {
		_, err := got.Write(line)
		return err
	})
	if err != nil || got.String() != complete {
		t.Fatalf("damaged log swallowed a complete record or exported a partial one: %d bytes, %v", got.Len(), err)
	}
}
