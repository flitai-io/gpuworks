package serverconfig

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Compute containers is the compute containers section: the ways into compute
// containers from outside (ADR 0173). Without it there is no SSH gateway.
type ComputeContainers struct {
	// SSHListen are the IP:port addresses the SSH gateway accepts on.
	SSHListen []string `yaml:"ssh_listen,omitempty"`
	// SSHAddress is the host:port users type when it is not an address of
	// SSHListen: a domain, a virtual IP or a forwarded port.
	SSHAddress string `yaml:"ssh_address,omitempty"`

	// HTTPAddress is where browsers reach the HTTP ports of containers. With
	// "*" as the first part of its host, https://*.apps.example.com, every port
	// has a host name of its own there, which the server answers on its own
	// addresses. Otherwise it is the scheme and host of the ports of
	// HTTPListen, and may be left out like SSHAddress.
	HTTPAddress string `yaml:"http_address,omitempty"`
	// HTTPListen is a pool of ports, IP:first-last, for a site without a
	// wildcard domain: every HTTP port of a running container has one.
	HTTPListen string `yaml:"http_listen,omitempty"`
}

// maxHTTPPool bounds HTTPListen: the server listens on every port of it.
const maxHTTPPool = 2000

// Validate checks the addresses, and that the gateway does not take a port the
// server listens on already.
func (w ComputeContainers) Validate(server Listen) error {
	taken := map[int]bool{}
	for _, port := range Ports(Bindings(server)) {
		taken[port] = true
	}
	for _, addr := range w.SSHListen {
		_, raw, err := SplitAddr(addr)
		if err != nil {
			return fmt.Errorf("compute_containers.ssh_listen: %w", err)
		}
		port, err := strconv.Atoi(raw)
		if err != nil || taken[port] {
			return fmt.Errorf("compute_containers.ssh_listen: %q: the server listens on port %s itself", addr, raw)
		}
		taken[port] = true
	}
	if err := w.validateHTTP(taken); err != nil {
		return err
	}
	if w.SSHAddress == "" {
		return nil
	}
	if len(w.SSHListen) == 0 {
		return fmt.Errorf("compute_containers.ssh_address needs compute_containers.ssh_listen")
	}
	host, raw, err := net.SplitHostPort(w.SSHAddress)
	if port, convErr := strconv.Atoi(raw); err != nil || convErr != nil || host == "" || port < 1 || port > 65535 {
		return fmt.Errorf("compute_containers.ssh_address: %q is not host:port", w.SSHAddress)
	}
	return nil
}

// SSHEndpoint is the host and port users reach the gateway at: SSHAddress, or
// the first address it listens on, with the machine's own for a wildcard. ""
// means there is no gateway, or no address to name.
func (w ComputeContainers) SSHEndpoint(machine Host) (host, port string) {
	if len(w.SSHListen) == 0 {
		return "", ""
	}
	if w.SSHAddress != "" {
		host, port, _ = net.SplitHostPort(w.SSHAddress)
		return host, port
	}
	ip, port, err := SplitAddr(w.SSHListen[0])
	if err == nil && ip.IsUnspecified() {
		ip, err = DetectIP(machine)
	}
	if err != nil {
		return "", ""
	}
	return ip.String(), port
}

// validateHTTP checks the HTTP entry; taken are the ports in use already.
func (w ComputeContainers) validateHTTP(taken map[int]bool) error {
	address, err := parseHTTPAddress(w.HTTPAddress)
	if err != nil {
		return err
	}
	_, wildcard := strings.CutPrefix(address.Host, "*.")
	switch {
	case w.HTTPListen == "" && w.HTTPAddress != "" && !wildcard:
		return fmt.Errorf("compute_containers.http_address: %q has no wildcard host; use https://*.<domain>, or add compute_containers.http_listen", w.HTTPAddress)
	case w.HTTPListen != "" && wildcard:
		return errors.New("compute_containers.http_listen is not used with a wildcard compute_containers.http_address; keep one of them")
	case w.HTTPListen != "" && address.Port() != "":
		return fmt.Errorf("compute_containers.http_address: %q: the port comes from compute_containers.http_listen", w.HTTPAddress)
	}
	_, first, last, err := splitRange(w.HTTPListen)
	if err != nil {
		return err
	}
	for port := first; port <= last && port > 0; port++ {
		if taken[port] {
			return fmt.Errorf("compute_containers.http_listen: port %d is in use by the server itself", port)
		}
	}
	return nil
}

func parseHTTPAddress(raw string) (*url.URL, error) {
	if raw == "" {
		return &url.URL{}, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(strings.TrimPrefix(u.Host, "*."), "*") {
		return nil, fmt.Errorf("compute_containers.http_address: %q is not http(s)://host", raw)
	}
	return u, nil
}

// splitRange reads IP:first-last; "" is no range.
func splitRange(raw string) (ip net.IP, first, last int, err error) {
	if raw == "" {
		return nil, 0, 0, nil
	}
	low, high, ranged := strings.Cut(raw, "-")
	ip, port, err := SplitAddr(low)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("compute_containers.http_listen: %w", err)
	}
	first, err = strconv.Atoi(port)
	if last = first; err == nil && ranged {
		last, err = strconv.Atoi(high)
	}
	if err != nil || last < first || last > 65535 || last-first >= maxHTTPPool {
		return nil, 0, 0, fmt.Errorf("compute_containers.http_listen: %q is not IP:first-last with at most %d ports", raw, maxHTTPPool)
	}
	return ip, first, last, nil
}

// HTTPEntry is where the HTTP ports of containers are reached. The zero value
// is a site without one.
type HTTPEntry struct {
	Scheme string
	// Domain is the wildcard domain, Port the one browsers use for it when
	// it is not the scheme's own.
	Domain, Port string
	// Host has the ports First to Last, on which the server listens at IP.
	Host        string
	IP          net.IP
	First, Last int
}

// HTTPEntry reads the HTTP entry of a valid configuration. serverTLS: the
// server ends TLS itself, also on the pool's ports.
func (w ComputeContainers) HTTPEntry(machine Host, serverTLS bool) HTTPEntry {
	address, err := parseHTTPAddress(w.HTTPAddress)
	if err != nil {
		return HTTPEntry{}
	}
	if domain, wildcard := strings.CutPrefix(address.Hostname(), "*."); wildcard {
		return HTTPEntry{Scheme: address.Scheme, Domain: domain, Port: address.Port()}
	}
	out := HTTPEntry{Scheme: address.Scheme, Host: address.Hostname()}
	if out.IP, out.First, out.Last, err = splitRange(w.HTTPListen); err != nil || out.First == 0 {
		return HTTPEntry{}
	}
	if out.Host != "" {
		return out
	}
	out.Scheme = map[bool]string{false: "http", true: "https"}[serverTLS]
	ip := out.IP
	if ip.IsUnspecified() {
		if ip, err = DetectIP(machine); err != nil {
			return HTTPEntry{}
		}
	}
	out.Host = ip.String()
	return out
}
