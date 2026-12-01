package appspec

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoComposeFile is returned by LoadDir when the directory holds neither
// compose.yaml nor compose.yml.
var ErrNoComposeFile = errors.New("no " + ComposeFile + " or " + ComposeFileAlt + " in the directory")

// ErrTwoComposeFiles is returned by LoadDir when the directory holds both
// compose.yaml and compose.yml: compose would read one and silently skip the
// other.
var ErrTwoComposeFiles = errors.New("both " + ComposeFile + " and " + ComposeFileAlt + " are present; keep one")

// LoadDir reads and parses the app in dir. The error is about reading the
// directory (it does not exist, holds no compose file, cannot be read);
// what is wrong with the file comes back as problems.
func LoadDir(dir string) (*Spec, []Problem, error) {
	f, err := ComposePath(dir)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return nil, nil, err
	}
	spec, problems := Parse(data)
	return spec, problems, nil
}

// ComposePath is the compose file of the app in dir.
func ComposePath(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s: %w", dir, errNotDir)
	}
	var found []string
	for _, name := range []string{ComposeFile, ComposeFileAlt} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			found = append(found, p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%s: %w", dir, ErrNoComposeFile)
	case 2:
		return "", fmt.Errorf("%s: %w", dir, ErrTwoComposeFiles)
	}
	return found[0], nil
}

var errNotDir = errors.New("not a directory")

// IgnoredReason says why the platform ignores the key at path, one of a
// service's IgnoredOnPlatform.
func IgnoredReason(path string) string {
	key := path[strings.LastIndexByte(path, '.')+1:]
	switch key {
	case "ports":
		return "the platform runs containers in the host network and opens the web entry itself; ports only publishes the web port under plain compose"
	case "build":
		return "the platform runs the published image; build is for `docker compose build` while developing"
	default:
		return "the platform's scheduler assigns the job's devices; this stanza only gives the job GPUs under plain compose"
	}
}
