package serverconfig

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// App entry port limits. Each port serves one app instance as its own origin
// (ADR 0141), so the pool is small on purpose; it is off unless apps_listen
// names ports.
const (
	AppsMinPort  = 1024
	AppsMaxPorts = 100
)

// AppsAddrs expands apps_listen into one IP:port per entry port. An entry is
// IP:port or IP:start-end with an IP literal; ports are 1024 or above, at most
// AppsMaxPorts in all, and no port appears twice: the local port is how a
// request finds its instance, so two addresses on one port would be one
// instance reachable twice.
func AppsAddrs(entries []string) ([]string, error) {
	var out []string
	seen := map[int]string{}
	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		host, ports, err := net.SplitHostPort(entry)
		if err != nil {
			return nil, fmt.Errorf("apps_listen: %q is not IP:port or IP:start-end", raw)
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return nil, fmt.Errorf("apps_listen: %q: %q is not an IP address", raw, host)
		}
		start, end, err := portRange(ports)
		if err != nil {
			return nil, fmt.Errorf("apps_listen: %q: %w", raw, err)
		}
		for p := start; p <= end; p++ {
			if prev, dup := seen[p]; dup {
				return nil, fmt.Errorf("apps_listen: port %d appears in both %q and %q", p, prev, raw)
			}
			seen[p] = raw
			if len(seen) > AppsMaxPorts {
				return nil, fmt.Errorf("apps_listen: more than %d ports", AppsMaxPorts)
			}
			out = append(out, net.JoinHostPort(ip.String(), strconv.Itoa(p)))
		}
	}
	return out, nil
}

func portRange(s string) (int, int, error) {
	lo, hi, isRange := strings.Cut(s, "-")
	start, err := strconv.Atoi(strings.TrimSpace(lo))
	if err != nil {
		return 0, 0, fmt.Errorf("invalid port %q", lo)
	}
	end := start
	if isRange {
		if end, err = strconv.Atoi(strings.TrimSpace(hi)); err != nil {
			return 0, 0, fmt.Errorf("invalid port %q", hi)
		}
	}
	if start < AppsMinPort || end > 65535 || end < start {
		return 0, 0, fmt.Errorf("ports must be %d–65535 with start ≤ end", AppsMinPort)
	}
	return start, end, nil
}

// AppsPorts are the entry ports apps_listen opens, in configuration order.
func AppsPorts(entries []string) ([]int, error) {
	addrs, err := AppsAddrs(entries)
	if err != nil {
		return nil, err
	}
	ports := make([]int, 0, len(addrs))
	for _, addr := range addrs {
		_, p, _ := net.SplitHostPort(addr)
		n, _ := strconv.Atoi(p)
		ports = append(ports, n)
	}
	return ports, nil
}

// ValidateApps checks apps_listen on its own and against listen: a port the
// listen section uses is bound on 127.0.0.1 too (Bindings), so an entry port
// may not share it on any address.
func ValidateApps(entries []string, l Listen) error {
	ports, err := AppsPorts(entries)
	if err != nil || len(ports) == 0 || l.Empty() {
		return err
	}
	used := map[string]string{}
	for _, b := range Bindings(l) {
		if _, port, err := SplitAddr(b.Addr); err == nil {
			used[port] = b.Addr
		}
	}
	for _, p := range ports {
		if addr, ok := used[strconv.Itoa(p)]; ok {
			return fmt.Errorf("apps_listen: port %d is already used by listen address %s", p, addr)
		}
	}
	return nil
}
