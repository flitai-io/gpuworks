package debuglog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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
