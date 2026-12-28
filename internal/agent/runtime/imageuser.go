package runtime

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ImageUserResolver reports the numeric user an image's containers run as.
type ImageUserResolver interface {
	ImageUserID(ctx context.Context, image string) (int, error)
}

// CLI runs one command of a container runtime's CLI and returns its standard
// output.
type CLI func(ctx context.Context, args ...string) (string, error)

// ImageUserID resolves the configured user of a local image through a docker
// compatible CLI. A name is looked up in the image's own /etc/passwd, copied
// out of a container that is created and never started: nothing of the image
// runs.
func ImageUserID(ctx context.Context, cli CLI, image string) (int, error) {
	out, err := cli(ctx, "image", "inspect", "--format", "{{.Config.User}}", image)
	if err != nil {
		return 0, fmt.Errorf("inspect image %s: %w", image, err)
	}
	user, _, _ := strings.Cut(strings.TrimSpace(out), ":")
	if user == "" || user == "root" {
		return 0, nil
	}
	if uid, err := strconv.Atoi(user); err == nil && uid >= 0 {
		return uid, nil
	}
	// The command is never run; an image without one still needs one named.
	out, err = cli(ctx, "create", "--network", "none", image, "/bin/true")
	if err != nil {
		return 0, fmt.Errorf("create a container to read the users of %s: %w", image, err)
	}
	id := lastField(out)
	defer func() { _, _ = cli(context.WithoutCancel(ctx), "rm", "-f", id) }()
	dir, err := os.MkdirTemp("", "gpuworks-passwd-")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	passwd := filepath.Join(dir, "passwd")
	if _, err := cli(ctx, "cp", "-L", id+":/etc/passwd", passwd); err != nil {
		return 0, fmt.Errorf("read the users of %s: %w", image, err)
	}
	return passwdUID(passwd, user)
}

func lastField(out string) string {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

func passwdUID(path, name string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		parts := strings.Split(lines.Text(), ":")
		if len(parts) > 2 && parts[0] == name {
			return strconv.Atoi(parts[2])
		}
	}
	if err := lines.Err(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("the image has no user %q", name)
}
