//go:build linux && dqlite

package cluster

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// raiseCoreLimit sets this process's soft core limit to its hard limit and
// lets limitCoreDumps act again, so a helper started next shows whether the
// server lowered it. It restores both on cleanup.
func raiseCoreLimit(t *testing.T) syscall.Rlimit {
	t.Helper()
	var before syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &before); err != nil {
		t.Fatal(err)
	}
	if before.Max == 0 {
		t.Skip("the hard core file size limit is 0 here, so lowering the soft limit cannot be observed")
	}
	raised := syscall.Rlimit{Cur: before.Max, Max: before.Max}
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &raised); err != nil {
		t.Fatal(err)
	}
	coreDumpLimit = sync.Once{}
	t.Cleanup(func() {
		_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &before)
		coreDumpLimit = sync.Once{}
	})
	return raised
}

// coreLimitsOf is what a helper reported as its soft and hard core limits,
// in the shell's units ("unlimited" or 1024-byte blocks).
func coreLimitsOf(t *testing.T, report string) (soft, hard string) {
	t.Helper()
	fields := strings.Fields(report)
	if len(fields) != 2 {
		t.Fatalf("helper reported %q, want its soft and hard core limits", report)
	}
	return fields[0], fields[1]
}

func shellCoreLimit(limit uint64) string {
	if limit == ^uint64(0) {
		return "unlimited"
	}
	return strconv.FormatUint(limit/1024, 10)
}

// Every way of starting the database helper starts it with a soft core file
// limit of 0 and the server's hard limit (ADR 0146 decision 5, GWKS-1023):
// the running node, an offline command, and the isolated node used for
// recovery and conversion.
func TestEveryHelperStartsWithoutCoreDumps(t *testing.T) {
	limits := `"$(ulimit -Sc) $(ulimit -Hc)"`
	t.Run("running node", func(t *testing.T) {
		raised := raiseCoreLimit(t)
		report := filepath.Join(t.TempDir(), "limits")
		fakeHelper(t, `echo `+limits+` > `+report+`; `+fakeReady+`exec sleep 60`)
		process, _, err := startHelperUntilReady(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = process.stop(5 * time.Second) })
		raw, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		soft, hard := coreLimitsOf(t, string(raw))
		if soft != "0" || hard != shellCoreLimit(raised.Max) {
			t.Fatalf("the running helper has core limits soft=%s hard=%s, want soft=0 hard=%s", soft, hard, shellCoreLimit(raised.Max))
		}
	})
	t.Run("offline command", func(t *testing.T) {
		raised := raiseCoreLimit(t)
		fakeHelper(t, `echo `+limits)
		out, err := runHelper(t.Context(), "id")
		if err != nil {
			t.Fatal(err)
		}
		soft, hard := coreLimitsOf(t, string(out))
		if soft != "0" || hard != shellCoreLimit(raised.Max) {
			t.Fatalf("an offline helper command has core limits soft=%s hard=%s, want soft=0 hard=%s", soft, hard, shellCoreLimit(raised.Max))
		}
	})
	t.Run("isolated node", func(t *testing.T) {
		raised := raiseCoreLimit(t)
		fakeHelper(t, `echo "{\"bind\":\"$(ulimit -Sc) $(ulimit -Hc)\"}"; exec sleep 60`)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		bind, stop, err := openIsolatedNode(ctx, 1, "127.0.0.1:9001", t.TempDir(), "@probe", "127.0.0.1:9002")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stop() })
		soft, hard := coreLimitsOf(t, bind)
		if soft != "0" || hard != shellCoreLimit(raised.Max) {
			t.Fatalf("the isolated helper has core limits soft=%s hard=%s, want soft=0 hard=%s", soft, hard, shellCoreLimit(raised.Max))
		}
	})
}

// The server lowers its own soft limit and keeps the hard one, so an
// operator can raise the soft limit again while debugging.
func TestLimitCoreDumpsKeepsTheHardLimit(t *testing.T) {
	raised := raiseCoreLimit(t)
	limitCoreDumps()
	var now syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &now); err != nil {
		t.Fatal(err)
	}
	if now.Cur != 0 || now.Max != raised.Max {
		t.Fatalf("after limitCoreDumps the core limit is %+v, want soft 0 and hard %d", now, raised.Max)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &raised); err != nil {
		t.Fatalf("the soft limit cannot be raised again: %v", err)
	}
}
