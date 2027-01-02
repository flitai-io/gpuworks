package ccentry

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/sshgateway"
)

// Config is what the doors need.
type Config struct {
	// File are the settings of the server's configuration file. When there
	// are none, Settings are those administrators made, read anew each time.
	File     serverconfig.ComputeContainers
	Settings func() serverconfig.ComputeContainers
	// ServerPorts are the server's own TCP ports, Machine is the one it
	// runs on.
	ServerPorts func() []int
	Machine     serverconfig.Host
	// Master is the installation's secret.
	Master   string
	Accounts Accounts
	// Record notes an SSH connection (SSHAccess.Record).
	Record func(ctx context.Context, login auth.Claims, sess sshgateway.Session) (ended func(in, out int64), err error)
	// ServerTLS: the server ends TLS itself. TLS is its configuration, which
	// the pool's ports serve as well, nil for none.
	ServerTLS bool
	TLS       func() (*tls.Config, error)
	Bus       *bus.Bus
	// Topics say that an account, a key or a tenant changed, SettingsTopic
	// that a setting did.
	Topics        []string
	SettingsTopic string
	Log           *slog.Logger
}

// What to offer a site that opens the doors for the first time.
const (
	suggestedSSHListen  = "0.0.0.0:2222"
	suggestedHTTPListen = "0.0.0.0:20000-20099"
	suggestedTCPListen  = "0.0.0.0:21000-21099"
)

// lookEvery bounds how long a change of the settings made on another member
// goes unnoticed.
const lookEvery = 15 * time.Second

// Doors are the ways into compute containers from outside: the SSH gateway, the
// HTTP ports and the TCP ports. They follow the settings while the server runs; what a
// change does not touch keeps its connections.
type Doors struct {
	Config
	containers Containers
	keys       *portgateway.Keys
	// looking keeps two readers of the settings from each making doors.
	looking sync.Mutex
	now     atomic.Pointer[doorway]
}

var _ computecontainer.Entry = (*Doors)(nil)

// doorway is the doors by one version of the settings.
type doorway struct {
	asked     serverconfig.ComputeContainers
	addresses Addresses
	ssh       *sshDoor // nil without
	http      *httpDoor
	tcp       *tcpDoor
}

// NewDoors makes doors that are shut until Open.
func NewDoors(c Config) *Doors {
	d := &Doors{Config: c, keys: portgateway.NewKeys(c.Master)}
	d.now.Store(&doorway{})
	return d
}

// Open has the doors lead to containers, as the settings say. Nothing listens
// before Serve.
func (d *Doors) Open(containers Containers) {
	d.containers = containers
	d.now.Store(d.doorway(d.now.Load(), d.settings()))
}

func (d *Doors) settings() serverconfig.ComputeContainers {
	if !d.File.Empty() {
		return d.File
	}
	return d.Settings()
}

// doorway is what settings ask for, with the doors of last they leave alone.
func (d *Doors) doorway(last *doorway, settings serverconfig.ComputeContainers) *doorway {
	out := &doorway{asked: settings}
	if err := settings.Validate(d.ServerPorts()); err != nil {
		d.Log.Error("the ways into compute containers are not open", "err", err)
		settings = serverconfig.ComputeContainers{}
	}
	out.addresses = Addresses{HTTP: settings.HTTPEntry(d.Machine, d.ServerTLS), TCP: settings.TCPEntry(d.Machine), Keys: d.keys}
	out.addresses.SSHHost, out.addresses.SSHPort = settings.SSHEndpoint(d.Machine)
	switch {
	case len(settings.SSHListen) == 0:
	case last.ssh != nil && slices.Equal(last.ssh.addrs, settings.SSHListen):
		out.ssh = last.ssh
	default:
		out.ssh = d.newSSHDoor(settings.SSHListen)
	}
	switch entry := out.addresses.HTTP; {
	case entry.Scheme == "":
	case last.http != nil && reflect.DeepEqual(last.http.entry, entry):
		out.http = last.http
	default:
		out.http = d.newHTTPDoor(entry)
	}
	switch pool := out.addresses.TCP; {
	case pool.First == 0:
	case last.tcp != nil && reflect.DeepEqual(last.tcp.pool, pool):
		out.tcp = last.tcp
	default:
		out.tcp = d.newTCPDoor(pool)
	}
	return out
}

// SSH is the command that logs in to cc and the ssh_config lines for editors,
// empty until it runs; offered is whether the site has a gateway at all.
func (d *Doors) SSH(cc ccrow.ComputeContainer) (command, config string, offered bool) {
	return d.now.Load().addresses.SSH(cc)
}

// Port is where p is reached, or why it is not.
func (d *Doors) Port(cc ccrow.ComputeContainer, p ccrow.Port) (address, unavailable string) {
	return d.now.Load().addresses.Port(cc, p)
}

// Ticket is where the browser of login posts the ticket for a private port.
func (d *Doors) Ticket(cc ccrow.ComputeContainer, p ccrow.Port, login string) (address, ticket string) {
	return d.now.Load().addresses.Ticket(cc, p, login)
}

// Pools are the ports that are given to declared ports.
func (d *Doors) Pools() []ccrow.EntryPool {
	var out []ccrow.EntryPool
	at := d.now.Load()
	if at.http != nil && at.http.entry.Domain == "" {
		out = append(out, at.http.entryPool(ccrow.PortHTTP))
	}
	if at.tcp != nil {
		out = append(out, at.tcp.entryPool(ccrow.PortTCP))
	}
	return out
}

// Check refuses settings this server cannot serve. It does not try the
// addresses: State tells what became of them.
func (d *Doors) Check(settings serverconfig.ComputeContainers) error {
	return settings.Validate(d.ServerPorts())
}

// State is what became of the settings on this server, by the settings as they
// are now: whoever just changed them must not be told of the last ones.
func (d *Doors) State() dto.ComputeContainerEntryState {
	d.look()
	out := dto.ComputeContainerEntryState{FromFile: !d.File.Empty(),
		SuggestedSSHListen: suggestedSSHListen, SuggestedHTTPListen: suggestedHTTPListen, SuggestedTCPListen: suggestedTCPListen}
	at := d.now.Load()
	if at.ssh != nil {
		out.SSH = at.ssh.state(at.addresses.SSHHost, at.addresses.SSHPort, at.ssh.addrs)
	}
	if h := at.http; h != nil {
		out.HTTP = h.doorState()
	}
	if at.tcp != nil {
		out.TCP = at.tcp.doorState()
	}
	return out
}

// Wrap serves the ports that have host names of their own, on the server's own
// addresses, and leaves the rest to next.
func (d *Doors) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := d.now.Load().http; h != nil {
			h.gateway.Wrap(next).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Serve listens until ctx ends, as the settings say at any time.
func (d *Doors) Serve(ctx context.Context) {
	sub := d.Bus.Subscribe(64, slices.Concat(d.Topics, []string{ccrow.Topic, d.SettingsTopic})...)
	defer sub.Close()
	look := time.NewTicker(lookEvery)
	defer look.Stop()
	var ssh, ports, tcp served
	defer func() { ssh.stop(); ports.stop(); tcp.stop() }()
	d.look() // what changed before the subscription
	for {
		at := d.now.Load()
		ssh.follow(ctx, doorOf(at.ssh))
		ports.follow(ctx, doorOf(at.http))
		tcp.follow(ctx, doorOf(at.tcp))
		select {
		case <-ctx.Done():
			return
		case <-look.C:
			d.look()
		case ev, ok := <-sub.C():
			switch {
			case !ok:
				return
			case ev.Topic == d.SettingsTopic:
				d.look()
			default:
				container := ""
				if ev.Topic == ccrow.Topic {
					container = ev.Key
				}
				ssh.recheck(ctx, container)
				ports.recheck(ctx, container)
				tcp.recheck(ctx, container)
			}
		}
	}
}

// look reads the settings again.
func (d *Doors) look() {
	d.looking.Lock()
	defer d.looking.Unlock()
	at := d.now.Load()
	if settings := d.settings(); !reflect.DeepEqual(settings, at.asked) {
		d.now.Store(d.doorway(at, settings))
	}
}
