//go:build linux

package sshd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	osuser "os/user"
	"strconv"
	"strings"
	"syscall"
)

// account is the user a session runs as.
type account struct {
	name, home, shell string
	uid, gid          int
	groups            []uint32
}

type unknownUserError string

func (e unknownUserError) Error() string {
	return "the image has no user " + strconv.Quote(string(e))
}

const passwdFile = "/etc/passwd"

// lookup is the account a login as name gets. Only root can become another
// user: a container whose image runs as someone else has that one account, and
// every login gets it.
func lookup(name string) (account, error) {
	uid := os.Geteuid()
	if uid != 0 {
		return own(passwdFile, uid), nil
	}
	a, ok := find(passwdFile, func(fields []string) bool { return fields[0] == name })
	if !ok {
		if name != "root" {
			return account{}, unknownUserError(name)
		}
		return own(passwdFile, uid), nil // an image without a list of users
	}
	a.groups = groupsOf(name)
	return a, nil
}

// own is the account of this process.
func own(file string, uid int) account {
	a, ok := find(file, func(fields []string) bool { return fields[2] == strconv.Itoa(uid) })
	if !ok {
		a = account{name: strconv.Itoa(uid), home: os.Getenv("HOME"), uid: uid, gid: os.Getegid()}
		if uid == 0 {
			a.name = "root"
		}
	}
	a.shell = shellOf(a.shell)
	if a.home == "" {
		a.home = "/"
	}
	return a
}

// find is the first account of a passwd file that is.
func find(file string, is func(fields []string) bool) (account, bool) {
	f, err := os.Open(file)
	if err != nil {
		return account{}, false
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		// name:password:uid:gid:comment:home:shell
		fields := strings.Split(lines.Text(), ":")
		if len(fields) != 7 || !is(fields) {
			continue
		}
		uid, err1 := strconv.ParseUint(fields[2], 10, 32)
		gid, err2 := strconv.ParseUint(fields[3], 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		return account{name: fields[0], uid: int(uid), gid: int(gid), home: fields[5], shell: shellOf(fields[6])}, true
	}
	return account{}, false
}

func groupsOf(name string) []uint32 {
	u, err := osuser.Lookup(name)
	if err != nil {
		return nil
	}
	ids, err := u.GroupIds()
	if err != nil {
		return nil
	}
	var out []uint32
	for _, id := range ids {
		if n, err := strconv.ParseUint(id, 10, 32); err == nil {
			out = append(out, uint32(n))
		}
	}
	return out
}

// shellOf is the account's shell, or one the image has: many images name one
// they do not contain.
func shellOf(shell string) string {
	for _, s := range []string{shell, "/bin/bash", "/bin/sh"} {
		if info, err := os.Stat(s); s != "" && err == nil && info.Mode()&0o111 != 0 {
			return s
		}
	}
	return ""
}

// attributes make a process of a's in a session of its own.
func (a account) attributes() *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{Setsid: true}
	if os.Geteuid() == 0 && a.uid != 0 {
		attr.Credential = &syscall.Credential{Uid: uint32(a.uid), Gid: uint32(a.gid), Groups: a.groups}
	}
	return attr
}

// environment is the container's, as the image and the platform set it, with
// what a login states over it.
func (a account) environment(own ...string) []string {
	own = append(own, "USER="+a.name, "LOGNAME="+a.name, "HOME="+a.home, "SHELL="+a.shell)
	stated := map[string]bool{"PWD": true, "OLDPWD": true, "SHLVL": true, "TERM": true, "_": true}
	for _, e := range own {
		name, _, _ := strings.Cut(e, "=")
		stated[name] = true
	}
	var out []string
	for _, e := range os.Environ() {
		if name, _, _ := strings.Cut(e, "="); !stated[name] {
			out = append(out, e)
		}
	}
	return append(out, own...)
}

// has says whether the shell of a session would find the command name.
func (account) has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// dir is where a session starts: home, if the image has it.
func (a account) dir() string {
	if info, err := os.Stat(a.home); err == nil && info.IsDir() {
		return a.home
	}
	return "/"
}

// give makes path the account's, when this process may.
func (a account) give(path string, mode os.FileMode) error {
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("open %s to its user: %w", path, err)
	}
	if os.Geteuid() != 0 {
		return nil
	}
	return os.Chown(path, a.uid, a.gid)
}
