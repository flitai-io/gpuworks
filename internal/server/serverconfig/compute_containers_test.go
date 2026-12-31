package serverconfig

import (
	"net"
	"reflect"
	"strings"
	"testing"
)

func TestComputeContainersSection(t *testing.T) {
	server := Listen{Console: []string{"10.0.0.5:8800"}}
	machine := Host{RouteIP: func() (net.IP, error) { return net.ParseIP("10.0.0.5"), nil }}
	for name, tc := range map[string]struct {
		w          ComputeContainers
		refused    string
		host, port string
	}{
		"absent":              {},
		"one address":         {w: ComputeContainers{SSHListen: []string{"10.0.0.6:2222"}}, host: "10.0.0.6", port: "2222"},
		"every address":       {w: ComputeContainers{SSHListen: []string{"0.0.0.0:2222"}}, host: "10.0.0.5", port: "2222"},
		"a domain":            {w: ComputeContainers{SSHListen: []string{"0.0.0.0:2222"}, SSHAddress: "ssh.example.com:22"}, host: "ssh.example.com", port: "22"},
		"not an IP":           {w: ComputeContainers{SSHListen: []string{"ssh.example.com:2222"}}, refused: "not an IP"},
		"the console's port":  {w: ComputeContainers{SSHListen: []string{"0.0.0.0:8800"}}, refused: "8800"},
		"address, no gateway": {w: ComputeContainers{SSHAddress: "ssh.example.com:22"}, refused: "ssh_listen"},
		"address, no port":    {w: ComputeContainers{SSHListen: []string{"0.0.0.0:2222"}, SSHAddress: "ssh.example.com"}, refused: "host:port"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.w.Validate(Ports(Bindings(server)))
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("err = %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if host, port := tc.w.SSHEndpoint(machine); host != tc.host || port != tc.port {
				t.Fatalf("endpoint = %s %s, want %s %s", host, port, tc.host, tc.port)
			}
		})
	}
}

func TestComputeContainersHTTPEntry(t *testing.T) {
	server := Listen{Console: []string{"10.0.0.5:8800"}}
	machine := Host{RouteIP: func() (net.IP, error) { return net.ParseIP("10.0.0.5"), nil }}
	for name, tc := range map[string]struct {
		w       ComputeContainers
		tls     bool
		refused string
		want    HTTPEntry
	}{
		"absent":                 {},
		"wildcard":               {w: ComputeContainers{HTTPAddress: "https://*.apps.example.com:8443"}, want: HTTPEntry{Scheme: "https", Domain: "apps.example.com", Port: "8443"}},
		"pool":                   {w: ComputeContainers{HTTPListen: "0.0.0.0:30000-30099"}, want: HTTPEntry{Scheme: "http", PortPool: PortPool{Host: "10.0.0.5", IP: net.IPv4zero, First: 30000, Last: 30099}}},
		"pool, the server's TLS": {w: ComputeContainers{HTTPListen: "10.0.0.6:30000"}, tls: true, want: HTTPEntry{Scheme: "https", PortPool: PortPool{Host: "10.0.0.6", IP: net.ParseIP("10.0.0.6"), First: 30000, Last: 30000}}},
		"pool behind a proxy":    {w: ComputeContainers{HTTPListen: "0.0.0.0:30000-30001", HTTPAddress: "https://gpu.example.com"}, want: HTTPEntry{Scheme: "https", PortPool: PortPool{Host: "gpu.example.com", IP: net.IPv4zero, First: 30000, Last: 30001}}},

		"no wildcard, no pool":   {w: ComputeContainers{HTTPAddress: "https://apps.example.com"}, refused: "wildcard"},
		"both":                   {w: ComputeContainers{HTTPAddress: "https://*.apps.example.com", HTTPListen: "0.0.0.0:30000"}, refused: "keep one"},
		"the most":               {w: ComputeContainers{HTTPListen: "0.0.0.0:20000-21999"}, want: HTTPEntry{Scheme: "http", PortPool: PortPool{Host: "10.0.0.5", IP: net.IPv4zero, First: 20000, Last: 21999}}},
		"a port twice":           {w: ComputeContainers{HTTPAddress: "https://gpu.example.com:1", HTTPListen: "0.0.0.0:30000"}, refused: "http_listen"},
		"not a URL":              {w: ComputeContainers{HTTPAddress: "*.apps.example.com"}, refused: "http(s)://"},
		"a path":                 {w: ComputeContainers{HTTPAddress: "https://*.apps.example.com/x"}, refused: "http(s)://"},
		"wildcard in the middle": {w: ComputeContainers{HTTPAddress: "https://a.*.example.com"}, refused: "http(s)://"},
		"the console's port":     {w: ComputeContainers{HTTPListen: "0.0.0.0:8000-8900"}, refused: "8800"},
		"the SSH gateway's port": {w: ComputeContainers{SSHListen: []string{"0.0.0.0:2222"}, HTTPListen: "0.0.0.0:2200-2300"}, refused: "2222"},
		"backwards":              {w: ComputeContainers{HTTPListen: "0.0.0.0:300-200"}, refused: "first-last"},
		"too many":               {w: ComputeContainers{HTTPListen: "0.0.0.0:20000-22000"}, refused: "2000"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.w.Validate(Ports(Bindings(server)))
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("err = %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := tc.w.HTTPEntry(machine, tc.tls)
			if !got.IP.Equal(tc.want.IP) {
				t.Errorf("IP = %v, want %v", got.IP, tc.want.IP)
			}
			got.IP, tc.want.IP = nil, nil
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("entry = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestComputeContainersTCPEntry(t *testing.T) {
	machine := Host{RouteIP: func() (net.IP, error) { return net.ParseIP("10.0.0.5"), nil }}
	for name, tc := range map[string]struct {
		w       ComputeContainers
		refused string
		want    PortPool
	}{
		"absent":              {},
		"pool":                {w: ComputeContainers{TCPListen: "0.0.0.0:21000-21099"}, want: PortPool{Host: "10.0.0.5", IP: net.IPv4zero, First: 21000, Last: 21099}},
		"a domain":            {w: ComputeContainers{TCPListen: "0.0.0.0:21000", TCPAddress: "gpu.example.com"}, want: PortPool{Host: "gpu.example.com", IP: net.IPv4zero, First: 21000, Last: 21000}},
		"beside a wildcard":   {w: ComputeContainers{HTTPAddress: "https://*.apps.example.com", TCPListen: "0.0.0.0:21000"}, want: PortPool{Host: "10.0.0.5", IP: net.IPv4zero, First: 21000, Last: 21000}},
		"address, no pool":    {w: ComputeContainers{TCPAddress: "gpu.example.com"}, refused: "tcp_listen"},
		"address with a port": {w: ComputeContainers{TCPListen: "0.0.0.0:21000", TCPAddress: "gpu.example.com:21000"}, refused: "tcp_address"},
		"a URL":               {w: ComputeContainers{TCPListen: "0.0.0.0:21000", TCPAddress: "https://gpu.example.com"}, refused: "tcp_address"},
		"the HTTP ports":      {w: ComputeContainers{HTTPListen: "0.0.0.0:20000-20099", TCPListen: "0.0.0.0:20099-20199"}, refused: "tcp_listen: port 20099"},
		"the console's port":  {w: ComputeContainers{TCPListen: "0.0.0.0:8800"}, refused: "8800"},
		"too many":            {w: ComputeContainers{TCPListen: "0.0.0.0:20000-22000"}, refused: "2000"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.w.Validate([]int{8800})
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("err = %v, want %q", err, tc.refused)
				}
				return
			}
			if got := tc.w.TCPEntry(machine); err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%+v %v, want %+v", got, err, tc.want)
			}
		})
	}
}
