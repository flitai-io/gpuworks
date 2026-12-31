package ccnet

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
)

// Addresses are the IPv4 addresses the running ones of the containers names
// have. One that is stopped or gone has none; one that runs and whose address
// cannot be told is an error, beside the addresses of the others.
func Addresses(ctx context.Context, run Runner, cli string, names []string) (map[string]netip.Addr, error) {
	const format = `{{.Name}} {{.State.Running}} {{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}`
	out, failed := run(ctx, "", cli, append([]string{"inspect", "--format", format}, names...)...)
	addresses := map[string]netip.Addr{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[1] != "true" && fields[1] != "false") {
			if len(fields) > 0 && !strings.Contains(strings.ToLower(line), "no such") {
				return addresses, fmt.Errorf("inspect containers: %s", strings.TrimSpace(line))
			}
			continue
		}
		if fields[1] == "false" {
			continue
		}
		name := strings.TrimPrefix(fields[0], "/")
		for _, field := range fields[2:] {
			if addr, err := netip.ParseAddr(field); err == nil && addr.Is4() {
				addresses[name] = addr
			}
		}
		if !addresses[name].IsValid() {
			return addresses, fmt.Errorf("the address of container %s is not known", name)
		}
	}
	if failed != nil && strings.TrimSpace(out) == "" {
		return addresses, fmt.Errorf("inspect containers: %w", failed)
	}
	return addresses, nil
}
