//go:build unix

package debuglog

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRollingShortWritePreservesCompleteRecords(t *testing.T) {
	// The file size limit applies to the whole process.
	const child = "GPUWORKS_TEST_ROLLING_SHORT_WRITE"
	if os.Getenv(child) != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRollingShortWritePreservesCompleteRecords$", "-test.count=1")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("short write: %v\n%s", err, out)
		}
		return
	}

	dir := t.TempDir()
	now := time.Now()
	prefix := "time=" + now.Format(time.RFC3339Nano) + " level=DEBUG msg="
	before, after := prefix+"before\n", prefix+"after\n"
	r, err := NewRolling(dir, true, AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	out := rollingOutput{r}
	if _, err := out.Write([]byte(before)); err != nil {
		t.Fatal(err)
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 8192, Max: limit.Max}); err != nil {
		t.Fatal(err)
	}
	_, writeErr := out.Write([]byte(prefix + strings.Repeat("x", 16384) + "\n"))
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(writeErr, syscall.EFBIG) {
		t.Fatalf("write past the file limit = %v, want EFBIG", writeErr)
	}
	if _, err := out.Write([]byte(after)); err != nil {
		t.Fatal(err)
	}
	r.Close()
	if r.bytes != chargedBytes(int64(len(before+after))) {
		t.Fatalf("failed write consumed retention budget: charged %d bytes", r.bytes)
	}

	r, err = NewRolling(dir, true, AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var got bytes.Buffer
	if err := r.WriteLogs(t.Context(), now, now, &got); err != nil {
		t.Fatal(err)
	}
	if got.String() != before+after {
		t.Fatalf("records after restarting: got %d bytes, want only the complete records (%d bytes)", got.Len(), len(before+after))
	}
}

type fullSegment struct{ segmentFile }

func (f fullSegment) Write(p []byte) (int, error) {
	n, err := f.segmentFile.Write(p[:len(p)/2])
	if err != nil {
		return n, err
	}
	return n, syscall.ENOSPC
}

func TestRollingENOSPCRollsBackPartialRecordAndOffset(t *testing.T) {
	r, err := NewRolling(t.TempDir(), true, AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := rollingOutput{r}
	now := time.Now()
	prefix := "time=" + now.Format(time.RFC3339Nano) + " level=DEBUG msg="
	before, after := prefix+"before\n", prefix+"after\n"
	if _, err := out.Write([]byte(before)); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	part := r.current
	file := part.file
	part.file = fullSegment{file}
	r.mu.Unlock()
	n, err := out.Write([]byte(prefix + strings.Repeat("x", 16384) + "\n"))
	if n != 0 || !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("failed write returned %d, %v", n, err)
	}
	r.mu.Lock()
	part.file = file
	r.mu.Unlock()
	if _, err := out.Write([]byte(after)); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	cut, err := r.WriteRecentLogs(t.Context(), now, now, &got, int64(len(before+after)))
	if err != nil || cut || got.String() != before+after {
		t.Fatalf("failed write corrupted export: %d bytes, cut=%v, %v", got.Len(), cut, err)
	}
}
