package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoggerSameStderrDestinationStaysWithinRotation(t *testing.T) {
	for _, alias := range []string{"direct", "hardlink", "symlink"} {
		for _, oversized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/oversized=%t", alias, oversized), func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "server.log")
				initial := ""
				if oversized {
					initial = strings.Repeat("x", 256)
				}
				if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
					t.Fatal(err)
				}
				stderrPath := path
				if alias != "direct" {
					stderrPath = filepath.Join(dir, "stderr")
					link := os.Link
					if alias == "symlink" {
						link = os.Symlink
					}
					if err := link(path, stderrPath); err != nil {
						t.Fatal(err)
					}
				}
				stderr, err := os.OpenFile(stderrPath, os.O_WRONLY|os.O_APPEND, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer stderr.Close()
				saved := os.Stderr
				os.Stderr = stderr
				defer func() { os.Stderr = saved }()
				log, closeLog, queues := newLogger(slog.New(slog.NewTextHandler(io.Discard, nil)), FileOptions{
					Path: path, MaxBytes: 128, Keep: 1,
				})
				defer closeLog()
				log.Info("unique-marker")
				drain(t, queues)
				if got := strings.Count(read(t, path), "unique-marker"); got != 1 {
					t.Fatalf("active file has %d copies of one record", got)
				}
				for i := 0; i < 20; i++ {
					log.Info("rotate", "record", i)
				}
				drain(t, queues)
				before, err := stderr.Stat()
				if err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 20; i++ {
					log.Info("after-rotation", "record", i)
				}
				drain(t, queues)
				after, err := stderr.Stat()
				if err != nil {
					t.Fatal(err)
				}
				if after.Size() != before.Size() {
					t.Fatalf("retired stderr inode still growing: %d -> %d", before.Size(), after.Size())
				}
				if oversized && after.Size() != int64(len(initial)) {
					t.Fatalf("startup-rotated inode changed: size=%d", after.Size())
				}
				if got := read(t, path); !strings.Contains(got, "after-rotation") || !strings.Contains(got, "record=19") {
					t.Fatalf("latest record missing: %q", got)
				}
				for _, name := range []string{path, path + ".1"} {
					info, err := os.Stat(name)
					if err != nil {
						t.Fatal(err)
					}
					if info.Size() > 128 {
						t.Fatalf("rotation cap exceeded: %s size=%d", name, info.Size())
					}
				}
			})
		}
	}
}

func TestLoggerUnwritableStderrPreservesHealthyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stderr.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stderr, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	saved := os.Stderr
	os.Stderr = stderr
	defer func() { os.Stderr = saved }()
	logPath := filepath.Join(t.TempDir(), "server.log")
	log, closeLog, queues := newLogger(slog.New(slog.NewTextHandler(stderr, nil)), FileOptions{Path: logPath, Keep: 1})
	defer closeLog()
	log.Info("healthy-file-marker")
	drain(t, queues)
	if !strings.Contains(read(t, logPath), "healthy-file-marker") {
		t.Fatal("failed stderr write prevented the healthy log file from receiving the record")
	}
}

func TestFileDiagnosticsHonorConfiguredVerbosity(t *testing.T) {
	for _, tt := range []struct {
		name     string
		level    slog.Leveler
		fileOnly bool
		wantFile string
		wantErr  string
	}{
		{"default", nil, false, "debug info warn", "info warn"},
		{"file only", nil, true, "debug info warn", ""},
		{"explicit info", slog.LevelInfo, false, "info warn", "info warn"},
		{"explicit warn", slog.LevelWarn, false, "warn", "warn"},
		{"explicit debug", slog.LevelDebug, false, "debug info warn", "debug info warn"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			stderr, err := os.Create(filepath.Join(dir, "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			saved := os.Stderr
			os.Stderr = stderr
			t.Cleanup(func() { os.Stderr = saved; stderr.Close() })
			path := filepath.Join(dir, "server.log")
			log, closeLog := NewLogger(slog.New(slog.NewTextHandler(stderr, nil)), FileOptions{
				Path: path, Keep: 1, Level: tt.level, FileOnly: tt.fileOnly,
			})
			log = log.WithGroup("component").With("name", "probe")
			log.Debug("debug")
			log.Info("info")
			log.Warn("warn")
			closeLog()
			for _, out := range []struct{ path, want string }{{path, tt.wantFile}, {stderr.Name(), tt.wantErr}} {
				got := read(t, out.path)
				for _, msg := range []string{"debug", "info", "warn"} {
					record := "msg=" + msg + " component.name=probe"
					want := 0
					if strings.Contains(out.want, msg) {
						want = 1
					}
					if strings.Count(got, record) != want {
						t.Errorf("%s: want %d copies of %q, got %q", filepath.Base(out.path), want, record, got)
					}
				}
			}
			if tt.level == nil {
				log.Debug("debug-after-close")
				if got := read(t, stderr.Name()); strings.Contains(got, "debug-after-close") {
					t.Fatalf("file-only diagnostics escaped to stderr after close: %s", got)
				}
			}
		})
	}
}
