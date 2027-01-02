package ccentry

import (
	"cmp"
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

// Addresses tells users where the ways in are, by one version of the settings.
// The zero value is a site that has none.
type Addresses struct {
	// SSHHost and SSHPort are the gateway as users reach it.
	SSHHost, SSHPort string
	// HTTP is where HTTP ports are, Keys what signs browsers in to the
	// private ones.
	HTTP serverconfig.HTTPEntry
	// TCP are the server's ports TCP ports are at.
	TCP  serverconfig.PortPool
	Keys *portgateway.Keys
}

// gatewayUser is what the commands name for the gateway, which looks at the
// key alone.
const gatewayUser = "gw"

// SSH is the command that logs in to cc and the ssh_config lines for editors,
// empty until it runs; offered is whether the site has a gateway at all.
func (a Addresses) SSH(cc ccrow.ComputeContainer) (command, config string, offered bool) {
	if a.SSHHost == "" {
		return "", "", false
	}
	if cc.State != proto.ComputeContainerRunning {
		return "", "", true
	}
	host := a.SSHHost
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	jump := fmt.Sprintf("%s@%s:%s", gatewayUser, host, a.SSHPort)
	user := cmp.Or(cc.SSHUser, computecontainer.DefaultSSHUser)
	return fmt.Sprintf("ssh -J %s %s@%s", jump, user, cc.ID),
		fmt.Sprintf("Host %s\n  HostName %s\n  User %s\n  ProxyJump %s\n", cc.ID, cc.ID, user, jump),
		true
}

// Port is where a port of a running compute container is reached: a URL, or
// host:port for TCP. Without an entry it is reached through SSH alone.
func (a Addresses) Port(cc ccrow.ComputeContainer, p ccrow.Port) (address, unavailable string) {
	if p.Protocol == ccrow.PortTCP {
		return a.tcpPort(cc, p)
	}
	host := a.HTTP.Host
	port := strconv.Itoa(p.EntryPort)
	switch {
	case a.HTTP.Scheme == "":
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

func (a Addresses) tcpPort(cc ccrow.ComputeContainer, p ccrow.Port) (address, unavailable string) {
	switch {
	case a.TCP.First == 0:
		return "", messages.ErrorComputeContainerEntryOff
	case cc.State != proto.ComputeContainerRunning:
		return "", ""
	case p.EntryPort < a.TCP.First || p.EntryPort > a.TCP.Last:
		return "", messages.ErrorComputeContainerEntryWaiting
	}
	return net.JoinHostPort(a.TCP.Host, strconv.Itoa(p.EntryPort)), ""
}

// Ticket is where the browser of login posts the ticket for a private port.
func (a Addresses) Ticket(cc ccrow.ComputeContainer, p ccrow.Port, login string) (address, ticket string) {
	address, unavailable := a.Port(cc, p)
	if address == "" || unavailable != "" {
		return "", ""
	}
	return strings.TrimSuffix(address, "/") + portgateway.EnterPath, a.Keys.Ticket(portgateway.Target{Container: cc.ID, Port: p.Port}, login)
}
