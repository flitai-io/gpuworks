// Package xfsquota puts an XFS project quota on a directory, where the
// filesystem and the node allow it.
package xfsquota

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/commandlog"
)

// SuperMagic identifies an XFS filesystem in statfs(2).
const SuperMagic = 0x58465342

// Tool is the four facts a quota depends on: what filesystem a directory is
// on, what the kernel says is mounted where, where xfs_quota is and what
// running it does. A nil field reads the host.
type Tool struct {
	FilesystemType func(dir string) (int64, error)
	MountTable     func() (io.ReadCloser, error)
	Binary         func() (string, error)
	Run            func(binary string, args []string) (string, error)
	// Timeout bounds one xfs_quota call of the default Run; zero is 10s.
	Timeout time.Duration
}

// ErrRefused: xfs_quota was run and did not set the quota.
var ErrRefused = errors.New("xfs_quota was refused")

// Apply asks XFS to hold dir to limit bytes (0: no limit) as project quota
// number project. The error says why there is none. Releasing a project is
// not needed: removing the directory releases its blocks.
func (t Tool) Apply(dir string, project uint32, limit int64) error {
	// xfs_quota splits its -c command on blanks: such a path would name
	// another directory.
	if strings.ContainsAny(dir, " \t\n\"'\\") {
		return errors.New("the path cannot be written in an xfs_quota command")
	}
	mountPoint, err := t.mount(dir)
	if err != nil {
		return err
	}
	find := t.Binary
	if find == nil {
		find = func() (string, error) { return exec.LookPath("xfs_quota") }
	}
	binary, err := find()
	if err != nil {
		return errors.New("xfs_quota is not installed")
	}
	id := strconv.FormatUint(uint64(project), 10)
	args := []string{
		"-x",
		"-c", fmt.Sprintf("project -s -p %s %s", dir, id),
		"-c", fmt.Sprintf("limit -p bhard=%d %s", limit, id),
		mountPoint,
	}
	run := t.Run
	if run == nil {
		run = t.exec
	}
	execution := commandlog.Start(binary + " " + strings.Join(args, " "))
	output, err := run(binary, args)
	execution.Finish(output, err)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return nil
}

func (t Tool) exec(binary string, args []string) (string, error) {
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, binary, args...).CombinedOutput()
	return string(output), err
}

// mount is the mount point holding dir, or why no project quota can be set.
func (t Tool) mount(dir string) (string, error) {
	fsType := t.FilesystemType
	if fsType == nil {
		fsType = filesystemType
	}
	kind, err := fsType(dir)
	if err != nil {
		return "", fmt.Errorf("the directory could not be inspected: %w", err)
	}
	if kind != SuperMagic {
		return "", errors.New("the filesystem is not XFS")
	}
	open := t.MountTable
	if open == nil {
		open = func() (io.ReadCloser, error) { return os.Open("/proc/self/mounts") }
	}
	table, err := open()
	if err != nil {
		return "", fmt.Errorf("the mount table could not be read: %w", err)
	}
	defer table.Close()
	point, ok := MountPoint(table, dir)
	if !ok {
		return "", errors.New("the filesystem is not mounted with prjquota")
	}
	return point, nil
}

// MountPoint finds the longest XFS mount point that is a prefix of dir and
// carries a project quota option. The longest match is the mount dir actually
// lives on, which is the one xfs_quota has to be pointed at.
func MountPoint(table io.Reader, dir string) (string, bool) {
	dir = filepath.Clean(dir)
	best, found := "", false
	scanner := bufio.NewScanner(table)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 || fields[2] != "xfs" || !hasProjectQuotaOption(fields[3]) {
			continue
		}
		point := filepath.Clean(unescapeMountField(fields[1]))
		if point != dir && !strings.HasPrefix(dir, strings.TrimSuffix(point, "/")+"/") {
			continue
		}
		if !found || len(point) > len(best) {
			best, found = point, true
		}
	}
	return best, found
}

func hasProjectQuotaOption(options string) bool {
	for _, option := range strings.Split(options, ",") {
		if option == "prjquota" || option == "pquota" {
			return true
		}
	}
	return false
}

// unescapeMountField decodes the octal escapes /proc/self/mounts uses for
// spaces, tabs, newlines and backslashes in a path.
func unescapeMountField(value string) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	var out strings.Builder
	for index := 0; index < len(value); index++ {
		if value[index] == '\\' && index+3 < len(value) {
			if decoded, err := strconv.ParseUint(value[index+1:index+4], 8, 8); err == nil {
				out.WriteByte(byte(decoded))
				index += 3
				continue
			}
		}
		out.WriteByte(value[index])
	}
	return out.String()
}
