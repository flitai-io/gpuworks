package ccentry

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// Addresses tells users where the ways in are. The zero value is a site that
// has none.
type Addresses struct {
	// SSHHost and SSHPort are the gateway as users reach it.
	SSHHost, SSHPort string
	// HTTP is where HTTP ports are, Keys what signs browsers in to the
	// private ones.
	HTTP serverconfig.HTTPEntry
	Keys *portgateway.Keys
}

var _ computecontainer.Entry = Addresses{}

// gatewayUser is what the commands name for the gateway, which looks at the
// key alone; loginUser is the account inside the container.
const (
	gatewayUser = "gw"
	loginUser   = "root"
)

// SSH is the command that logs in to cc and the ssh_config lines for editors.
func (a Addresses) SSH(cc ccrow.ComputeContainer) (command, config string) {
	if a.SSHHost == "" {
		return "", ""
	}
	host := a.SSHHost
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	jump := fmt.Sprintf("%s@%s:%s", gatewayUser, host, a.SSHPort)
	return fmt.Sprintf("ssh -J %s %s@%s", jump, loginUser, cc.ID),
		fmt.Sprintf("Host %s\n  HostName %s\n  User %s\n  ProxyJump %s\n", cc.ID, cc.ID, loginUser, jump)
}

// Port is the URL of an HTTP port of a running compute container. Other ports are not
// reachable from outside but through SSH.
func (a Addresses) Port(cc ccrow.ComputeContainer, p ccrow.Port) (address, unavailable string) {
	host := a.HTTP.Host
	port := strconv.Itoa(p.EntryPort)
	switch {
	case a.HTTP.Scheme == "" || p.Protocol != ccrow.PortHTTP:
		return "", messages.ErrorComputeContainerEntryOff
	case cc.State != proto.ComputeContainerRunning:
		return "", ""
	case a.HTTP.Domain != "":
		host, port = portgateway.Target{Container: cc.ID, Port: p.Port}.Label()+"."+a.HTTP.Domain, a.HTTP.Port
	case p.EntryPort < a.HTTP.First || p.EntryPort > a.HTTP.Last:
		return "", messages.ErrorComputeContainerEntryWaiting
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	}
	return (&url.URL{Scheme: a.HTTP.Scheme, Host: host, Path: "/"}).String(), ""
}

// Ticket is where the browser of login posts the ticket for a private port.
func (a Addresses) Ticket(cc ccrow.ComputeContainer, p ccrow.Port, login string) (address, ticket string) {
	address, unavailable := a.Port(cc, p)
	if address == "" || unavailable != "" {
		return "", ""
	}
	return strings.TrimSuffix(address, "/") + portgateway.EnterPath, a.Keys.Ticket(portgateway.Target{Container: cc.ID, Port: p.Port}, login)
}
