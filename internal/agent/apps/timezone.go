package apps

import (
	"os"
	"regexp"
	"strings"
)

// zoneNamePattern is an IANA zone name ("Asia/Shanghai", "Etc/GMT+8",
// "UTC"); anything else read from the host is not passed on.
var zoneNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)

// HostTimezone is the node's time zone name, for an app container's TZ (a
// container otherwise runs in UTC whatever the host says): /etc/timezone, or
// the part of /etc/localtime's link target after "zoneinfo/". "" when
// neither names a zone.
func HostTimezone() string { return hostTimezone(os.ReadFile, os.Readlink) }

func hostTimezone(readFile func(string) ([]byte, error), readlink func(string) (string, error)) string {
	if b, err := readFile("/etc/timezone"); err == nil {
		if name := strings.TrimSpace(string(b)); zoneNamePattern.MatchString(name) {
			return name
		}
	}
	if target, err := readlink("/etc/localtime"); err == nil {
		// Linux: /usr/share/zoneinfo/Asia/Shanghai; macOS:
		// /var/db/timezone/zoneinfo/Asia/Shanghai.
		_, name, ok := strings.Cut(target, "zoneinfo/")
		for _, variant := range []string{"posix/", "right/"} {
			name = strings.TrimPrefix(name, variant)
		}
		if ok && zoneNamePattern.MatchString(name) {
			return name
		}
	}
	return ""
}
