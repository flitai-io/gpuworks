package childargs

import (
	"slices"
	"strings"
	"testing"
)

func TestPicoChildRoutingAndOverride(t *testing.T) {
	var opts Options
	for _, pair := range [][2]string{
		{"dsfront-option", "hold-s=60"}, {"engine-option", "max-ctx=32768"},
		{"dsfront-option", "thinking"}, {"dsfront-option", "hold-s=30"},
		{"dsfront-option", "no-thinking"}, {"dsfront-option", "dump-dir=/dir with space/name=a"},
		{"dsfront-option", "thinking"}, {"engine-option", "setenv=FOO=1"}, {"engine-option", "setenv=BAR=2"},
	} {
		if err := opts.Set(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"serve", "--encoding", "1017"}
	wantFront := []string{"serve", "--encoding", "1017", "--hold-s", "30", "--no-thinking", "--dump-dir", "/dir with space/name=a", "--thinking"}
	if got := opts.Front(base); !slices.Equal(got, wantFront) {
		t.Fatalf("frontend = %q, want %q", got, wantFront)
	}
	tail := []string{"--dsfront-option", "opaque", "--slots", "16"}
	wantEngine := []string{"--max-ctx", "32768", "--setenv", "FOO=1", "--setenv", "BAR=2", "--dsfront-option", "opaque", "--slots", "16"}
	if got := opts.Engine(tail); !slices.Equal(got, wantEngine) {
		t.Fatalf("engine = %q, want %q", got, wantEngine)
	}
}

func TestPicoChildDefaultsAndInvalidFlags(t *testing.T) {
	var opts Options
	base := []string{"serve", "--engine-socket", "/run/engine.sock"}
	tail := []string{"--slots", "4"}
	if !slices.Equal(opts.Front(base), base) || !slices.Equal(opts.Engine(tail), tail) {
		t.Fatal("zero options changed the stock commands")
	}
	for _, v := range []string{"listen=abc", "engine-socket=x", "tokenizer=x", "model-name=x", "encoding=x",
		"prediction", "table-file=x", "admin-socket=x", "", "=30", "--bad", "has space=x"} {
		if err := opts.Set("dsfront-option", v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
	if err := opts.Set("other", "hold-s=5"); err == nil {
		t.Fatal("accepted unknown target")
	}
	if !slices.Equal(opts.Front(base), base) || !slices.Equal(opts.Engine(tail), tail) {
		t.Fatal("rejected option changed the commands")
	}
}

func TestPicoFrontendOptionArity(t *testing.T) {
	// The spark-max dsfront serve parser treats the presence of --thinking
	// as true and reads the token after --hold-s as its value.
	var opts Options
	if err := opts.Set("dsfront-option", "hold-s=30"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ input, message string }{
		{"thinking=false", "--thinking takes no value"},
		{"no-thinking=true", "--no-thinking takes no value"},
		{"no-loop-guard=", "--no-loop-guard takes no value"},
		{"hold-s", "--hold-s requires a value"},
		{"hold-s=", "--hold-s requires a value"},
		{"vision-addr", "--vision-addr requires a value"},
		{"tokenize-threads", "--tokenize-threads requires a value"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			err := opts.Set("dsfront-option", tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("Set(%q) error = %v, want %q", tc.input, err, tc.message)
			}
		})
	}
	if got := opts.Front(nil); !slices.Equal(got, []string{"--hold-s", "30"}) {
		t.Fatalf("rejected option changed frontend arguments: %q", got)
	}
}

func TestPicoFrontendValidationPreservesChildSpecificOptions(t *testing.T) {
	var opts Options
	for _, pair := range [][2]string{
		{"dsfront-option", "no-loop-guard"}, {"dsfront-option", "custom-switch"},
		{"dsfront-option", "custom-key=a=b"}, {"engine-option", "thinking=false"},
	} {
		if err := opts.Set(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	if got := opts.Front(nil); !slices.Equal(got, []string{"--no-loop-guard", "--custom-switch", "--custom-key", "a=b"}) {
		t.Fatalf("frontend argv = %q", got)
	}
	if got := opts.Engine(nil); !slices.Equal(got, []string{"--thinking", "false"}) {
		t.Fatalf("engine argv = %q", got)
	}
}

func TestPicoFrontDoesNotOverwriteLauncherArguments(t *testing.T) {
	var opts Options
	if err := opts.Set("dsfront-option", "hold-s=30"); err != nil {
		t.Fatal(err)
	}
	backing := []string{"serve", "--admin-socket", "/tmp/admin"}
	got := opts.Front(backing[:1])
	if backing[1] != "--admin-socket" || !slices.Equal(got, []string{"serve", "--hold-s", "30"}) {
		t.Fatalf("base %v, result %v", backing, got)
	}
}
