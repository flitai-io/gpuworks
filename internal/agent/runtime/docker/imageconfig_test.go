package docker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestImportChangesRestateTheImageConfiguration(t *testing.T) {
	cfg := imageConfig{
		User: "dev", WorkingDir: "/w $x", Env: []string{`PATH=/usr/bin`, `Q=a "b" $HOME \n`},
		Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{"echo $A"}, Labels: map[string]string{"k": "v w"},
		ExposedPorts: map[string]struct{}{"8000/tcp": {}}, Volumes: map[string]struct{}{"/data": {}}, StopSignal: "SIGINT",
	}
	cfg.Healthcheck = &struct {
		Test          []string
		Interval      time.Duration
		Timeout       time.Duration
		StartPeriod   time.Duration
		StartInterval time.Duration
		Retries       int
	}{Test: []string{"CMD-SHELL", "true || exit 1"}, Interval: time.Minute, Retries: 3}
	got, err := importChanges(cfg)
	want := []string{
		`ENV PATH="/usr/bin"`, `ENV Q="a \"b\" \$HOME \\n"`, `LABEL "k"="v w"`, "EXPOSE 8000/tcp", `VOLUME ["/data"]`,
		`WORKDIR /w \$x`, "USER dev", "STOPSIGNAL SIGINT", `ENTRYPOINT ["/bin/sh","-c"]`, `CMD ["echo $A"]`,
		"HEALTHCHECK --interval=1m0s --retries=3 CMD true || exit 1",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("changes = %q, %v", got, err)
	}
	if _, err := importChanges(imageConfig{Env: []string{"A=1\n2"}}); err == nil {
		t.Fatal("a value with a line break was accepted")
	}
}

// flattenDocker answers what Flatten asks and records the image commands.
func flattenDocker(t *testing.T, export, imp string) string {
	log := filepath.Join(t.TempDir(), "log")
	installFakeDocker(t, "case \"$1 $2\" in 'container inspect') echo sha256:abc;; "+
		"'image inspect') echo '{\"Env\":[\"A=1\"],\"Cmd\":[\"sh\"]}';; "+
		"'export '*) "+export+";; 'import '*) echo \"$*\" >> '"+log+"'; "+imp+";; "+
		"'image rm') echo \"$*\" >> '"+log+"';; esac")
	return log
}

func TestFlattenPipesTheExportIntoAnImport(t *testing.T) {
	out := filepath.Join(t.TempDir(), "stream")
	log := flattenDocker(t, "printf files", "cat > '"+out+"'")
	if err := New().Flatten(context.Background(), "gwcc-a", "img:1"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	args, _ := os.ReadFile(log)
	if string(got) != "files" || !strings.Contains(string(args), `import --change ENV A="1" --change CMD ["sh"] - img:1`) {
		t.Fatalf("stream %q, args %q", got, args)
	}
}

func TestFlattenFailures(t *testing.T) {
	t.Run("export", func(t *testing.T) {
		log := flattenDocker(t, "printf half; echo 'no space' >&2; exit 1", "cat >/dev/null")
		err := New().Flatten(context.Background(), "gwcc-a", "img:1")
		if err == nil || !strings.Contains(err.Error(), "no space") {
			t.Fatalf("err = %v", err)
		}
		if args, _ := os.ReadFile(log); !strings.Contains(string(args), "image rm img:1") {
			t.Fatalf("the cut image was kept: %q", args)
		}
	})
	t.Run("import", func(t *testing.T) {
		flattenDocker(t, "head -c 1000000 /dev/zero", "echo 'invalid reference' >&2; exit 1")
		err := New().Flatten(context.Background(), "gwcc-a", "img:1")
		if err == nil || !strings.Contains(err.Error(), "invalid reference") && !strings.Contains(err.Error(), "docker export") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestImageUserIDReadsTheImageWithoutRunningIt(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	for user, want := range map[string]int{"": 0, "root": 0, "1234:5": 1234, "dev": 1000} {
		installFakeDocker(t, "echo \"$*\" >> '"+log+"'\ncase \"$1\" in image) echo '"+user+"';; create) echo abc123;; "+
			"cp) printf 'root:x:0:0::/:/bin/sh\\ndev:x:1000:1000::/:/bin/sh\\n' > \"$4\";; esac")
		got, err := New().ImageUserID(context.Background(), "img")
		if err != nil || got != want {
			t.Errorf("user %q = %d, %v", user, got, err)
		}
	}
	args, _ := os.ReadFile(log)
	if strings.Contains(string(args), "run ") || strings.Contains(string(args), "start ") || !strings.Contains(string(args), "rm -f abc123") {
		t.Fatalf("argv = %q", args)
	}
}

func TestImageUserIDFailures(t *testing.T) {
	for name, script := range map[string]string{
		"no image":  "exit 1",
		"no passwd": "case \"$1\" in image) echo dev;; create) echo abc;; cp) echo 'no such file' >&2; exit 1;; esac",
		"no user":   "case \"$1\" in image) echo dev;; create) echo abc;; cp) echo 'root:x:0:0::/:/bin/sh' > \"$4\";; esac",
	} {
		installFakeDocker(t, script)
		if uid, err := New().ImageUserID(context.Background(), "img"); err == nil {
			t.Errorf("%s: uid %d", name, uid)
		}
	}
}
