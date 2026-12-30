package serverconfig

import (
	"errors"
	"fmt"
	"iter"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// ComputeContainers are the ways into compute containers from outside
// (ADR 0173): the section of the configuration file, which goes first, or what
// administrators set in the console. Empty, there is none.
type ComputeContainers struct {
	// SSHListen are the IP:port addresses the SSH gateway accepts on.
	SSHListen []string `yaml:"ssh_listen,omitempty" json:"ssh_listen"`
	// SSHAddress is the host:port users type when it is not an address of
	// SSHListen: a domain, a virtual IP or a forwarded port.
	SSHAddress string `yaml:"ssh_address,omitempty" json:"ssh_address"`

	// HTTPAddress is where browsers reach the HTTP ports of containers. With
	// "*" as the first part of its host, https://*.apps.example.com, every port
	// has a host name of its own there, which the server answers on its own
	// addresses. Otherwise it is the scheme and host of the ports of
	// HTTPListen, and may be left out like SSHAddress.
	HTTPAddress string `yaml:"http_address,omitempty" json:"http_address"`
	// HTTPListen is a pool of ports, IP:first-last, for a site without a
	// wildcard domain: every HTTP port of a running container has one.
	HTTPListen string `yaml:"http_listen,omitempty" json:"http_listen"`

	// TCPListen is a pool of ports like HTTPListen for the TCP ports of
	// containers, TCPAddress the host users connect to when it is not an
	// address of TCPListen. Whoever reaches a port of it is through: nothing in
	// a TCP connection says who opened it.
	TCPListen  string `yaml:"tcp_listen,omitempty" json:"tcp_listen"`
	TCPAddress string `yaml:"tcp_address,omitempty" json:"tcp_address"`
}

// maxPool bounds HTTPListen and TCPListen: the server listens on every port of
// them.
const maxPool = 2000

// Empty reports whether there is no way in.
func (w ComputeContainers) Empty() bool {
	return len(w.SSHListen) == 0 && w.SSHAddress == "" && w.HTTPListen == "" && w.HTTPAddress == "" && w.TCPListen == "" && w.TCPAddress == ""
}

// Validate checks the addresses, and that the gateway takes none of
// serverPorts, which the server listens on itself.
func (w ComputeContainers) Validate(serverPorts []int) error {
	taken := map[int]bool{}
	for _, port := range serverPorts {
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
	if err := w.validateTCP(taken); err != nil {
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
	return takeRange("http_listen", w.HTTPListen, taken)
}

func (w ComputeContainers) validateTCP(taken map[int]bool) error {
	switch {
	case w.TCPAddress != "" && w.TCPListen == "":
		return errors.New("compute_containers.tcp_address needs compute_containers.tcp_listen")
	case w.TCPAddress != "" && net.ParseIP(w.TCPAddress) == nil && !hostNameRE.MatchString(w.TCPAddress):
		return fmt.Errorf("compute_containers.tcp_address: %q is not a host name or an IP; the port comes from compute_containers.tcp_listen", w.TCPAddress)
	}
	return takeRange("tcp_listen", w.TCPListen, taken)
}

var hostNameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// takeRange adds the ports of raw, the value of field, to taken, or says which
// one is there already.
func takeRange(field, raw string, taken map[int]bool) error {
	pool, err := splitRange(raw)
	if err != nil {
		return fmt.Errorf("compute_containers.%s: %w", field, err)
	}
	for port := range pool.Ports() {
		if taken[port] {
			return fmt.Errorf("compute_containers.%s: port %d is in use by the server itself or another entry", field, port)
		}
		taken[port] = true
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

// PortPool is a range of ports the server listens on at IP, which users reach
// at Host. The zero value is none.
type PortPool struct {
	Host        string
	IP          net.IP
	First, Last int
}

// Ports are the ports of the pool.
func (p PortPool) Ports() iter.Seq[int] {
	return func(yield func(int) bool) {
		for port := p.First; port > 0 && port <= p.Last && yield(port); port++ {
		}
	}
}

// splitRange reads IP:first-last; "" is no range. It leaves the host out.
func splitRange(raw string) (PortPool, error) {
	if raw == "" {
		return PortPool{}, nil
	}
	low, high, ranged := strings.Cut(raw, "-")
	ip, port, err := SplitAddr(low)
	if err != nil {
		return PortPool{}, err
	}
	first, err := strconv.Atoi(port)
	last := first
	if err == nil && ranged {
		last, err = strconv.Atoi(high)
	}
	if err != nil || last < first || last > 65535 || last-first >= maxPool {
		return PortPool{}, fmt.Errorf("%q is not IP:first-last with at most %d ports", raw, maxPool)
	}
	return PortPool{IP: ip, First: first, Last: last}, nil
}

// portPool reads a range that users reach at host, or at the address it listens
// on, with the machine's own for a wildcard. None when there is no address to
// name.
func portPool(raw, host string, machine Host) PortPool {
	out, err := splitRange(raw)
	if err != nil || out.First == 0 {
		return PortPool{}
	}
	if out.Host = host; host != "" {
		return out
	}
	ip := out.IP
	if ip.IsUnspecified() {
		if ip, err = DetectIP(machine); err != nil {
			return PortPool{}
		}
	}
	out.Host = ip.String()
	return out
}

// TCPEntry is the pool of the TCP ports of a valid configuration.
func (w ComputeContainers) TCPEntry(machine Host) PortPool {
	return portPool(w.TCPListen, w.TCPAddress, machine)
}

// HTTPEntry is where the HTTP ports of containers are reached. The zero value
// is a site without one.
type HTTPEntry struct {
	Scheme string
	// Domain is the wildcard domain, Port the one browsers use for it when
	// it is not the scheme's own.
	Domain, Port string
	// PortPool has the ports of a site without a wildcard domain.
	PortPool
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
	out := HTTPEntry{Scheme: address.Scheme, PortPool: portPool(w.HTTPListen, address.Hostname(), machine)}
	switch {
	case out.Host == "":
		return HTTPEntry{}
	case out.Scheme == "":
		out.Scheme = map[bool]string{false: "http", true: "https"}[serverTLS]
	}
	return out
}
